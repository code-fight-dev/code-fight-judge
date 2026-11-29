//go:build integration

package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"code-fight-judge/internal/config"
	"code-fight-judge/internal/jobs"
	"code-fight-judge/internal/languages"
	"code-fight-judge/internal/sandbox"
)

func TestResourceMeasurementPilot(t *testing.T) {
	if os.Getenv("JUDGE_MEASUREMENT_PILOT") != "1" {
		t.Skip("set JUDGE_MEASUREMENT_PILOT=1 to collect resource measurements")
	}
	cfg, registry := realSandboxIntegrationConfig(t)
	tests := measurementTests(12)
	goProbe := measurementProbe{languages.GoLanguage, languages.GoVersion, `
func Solve(values []int) int {
	total := 0
	for _, value := range values { total += value }
	return total
}
`}
	pythonProbe := measurementProbe{languages.PythonLanguage, languages.PythonVersion, `
import json

def solve(input_data):
    total = 0
    for value in json.loads(input_data):
        total += value
    return total
`}
	nodeProbe := measurementProbe{languages.JavaScriptLanguage, languages.JavaScriptVersion, `
function Solve(values) {
    let total = 0;
    for (let i = 0; i < values.length; i++) total += values[i];
    return total;
}
`}
	for _, probe := range []measurementProbe{goProbe, pythonProbe, nodeProbe} {
		t.Run(probe.language, func(t *testing.T) {
			logMeasurements(t, measureResources(t.Context(), cfg, registry, probe, "serial", tests))
		})
	}

	t.Run("concurrent_node_workers", func(t *testing.T) {
		const workers = 2
		start := make(chan struct{})
		results := make(chan measurementRun, workers)
		for worker := range workers {
			go func() {
				<-start
				mode := fmt.Sprintf("concurrent-%d", worker+1)
				results <- measureResources(t.Context(), cfg, registry, nodeProbe, mode, tests)
			}()
		}
		close(start)
		runs := make([]measurementRun, 0, workers)
		for range workers {
			runs = append(runs, <-results)
		}
		for _, run := range runs {
			logMeasurements(t, run)
		}
	})

	t.Run("node_in_process_warmup", func(t *testing.T) {
		warmProbe := measurementProbe{languages.JavaScriptLanguage, languages.JavaScriptVersion, `
function checksum(values) {
    let total = 0;
    for (let i = 0; i < values.length; i++) total += values[i];
    return total;
}

function Solve(values) {
    let total = 0;
    const microseconds = [];
    for (let i = 0; i < 16; i++) {
        const start = performance.now();
        total += checksum(values);
        microseconds.push(Math.round((performance.now() - start) * 1000));
    }
    process.stderr.write(JSON.stringify(microseconds));
    return total / microseconds.length;
}
`}
		var warmTests []jobs.TestCase
		for _, test := range measurementTests(5) {
			if test.ExpectedOutput == "262144" {
				warmTests = append(warmTests, test)
			}
		}
		logMeasurements(t, measureResources(t.Context(), cfg, registry, warmProbe, "warmup", warmTests))
	})

	t.Run("python_memory_control", func(t *testing.T) {
		probe := measurementProbe{languages.PythonLanguage, languages.PythonVersion, `
def solve(input_data):
    data = bytearray(int(input_data) * 1024 * 1024)
    for offset in range(0, len(data), 4096):
        data[offset] = 1
    return len(data)
`}
		var controls []jobs.TestCase
		sizes := []int{0, 16, 64}
		for repeat := range 6 {
			for offset := range sizes {
				size := sizes[(repeat+offset)%len(sizes)]
				controls = append(controls, jobs.TestCase{
					ID: fmt.Sprintf("%d-%d", size, repeat+1), Input: strconv.Itoa(size),
					ExpectedOutput: strconv.Itoa(size * 1024 * 1024), Points: 1,
				})
			}
		}
		logMeasurements(t, measureResources(t.Context(), cfg, registry, probe, "memory-control", controls))
	})
}

type measurementProbe struct {
	language, version, source string
}

func measurementTests(repeats int) []jobs.TestCase {
	sizes := []int{0, 16_384, 262_144}
	inputs := []string{"[]", "", ""}
	for i, size := range sizes[1:] {
		inputs[i+1] = "[" + strings.Repeat("1,", size-1) + "1]"
	}
	tests := make([]jobs.TestCase, 0, repeats*len(sizes))
	for repeat := range repeats {
		for offset := range sizes {
			index := (repeat + offset) % len(sizes)
			tests = append(tests, jobs.TestCase{
				ID: fmt.Sprintf("%d-%d", sizes[index], repeat+1), Input: inputs[index],
				ExpectedOutput: strconv.Itoa(sizes[index]), Points: 1,
			})
		}
	}
	return tests
}

type measurementSample struct {
	Phase        string `json:"phase"`
	Case         string `json:"case,omitempty"`
	ExecutorUS   int64  `json:"executor_us"`
	SupervisorMS *int64 `json:"supervisor_ms"`
	PeakKiB      *int   `json:"peak_kib"`
	WarmupUS     []int  `json:"warmup_us,omitempty"`
}

type measurementRun struct {
	Language string              `json:"language"`
	Version  string              `json:"version"`
	Mode     string              `json:"mode"`
	Image    string              `json:"image"`
	Samples  []measurementSample `json:"samples"`
	err      error
}

type measurementExecutor struct {
	sandbox.Executor
	tests   []jobs.TestCase
	next    int
	warmup  bool
	samples []measurementSample
}

func (e *measurementExecutor) Execute(ctx context.Context, req sandbox.ExecuteRequest) (*sandbox.ExecuteResult, error) {
	start := time.Now()
	result, err := e.Executor.Execute(ctx, req)
	elapsed := time.Since(start)
	if err != nil {
		return nil, err
	}
	sample := measurementSample{Phase: "compile", ExecutorUS: elapsed.Microseconds()}
	if req.OutputDirReadOnly {
		if e.next >= len(e.tests) {
			return nil, fmt.Errorf("measurement executor received an unexpected extra test")
		}
		sample.Phase = "run"
		sample.Case = e.tests[e.next].ID
		e.next++
		if e.warmup {
			if err := json.Unmarshal([]byte(result.Stderr), &sample.WarmupUS); err != nil {
				return nil, fmt.Errorf("parse controlled warm-up probe: %w", err)
			}
			if len(sample.WarmupUS) != 16 {
				return nil, fmt.Errorf("warm-up probe reported %d passes, want 16", len(sample.WarmupUS))
			}
		}
	}
	if !result.TimeUnavailable {
		sample.SupervisorMS = &result.DurationMS
	}
	if result.PeakMemoryKB > 0 {
		sample.PeakKiB = &result.PeakMemoryKB
	}
	e.samples = append(e.samples, sample)
	return result, nil
}

func measureResources(ctx context.Context, cfg config.Config, registry *languages.Registry, probe measurementProbe, mode string, tests []jobs.TestCase) measurementRun {
	definition, _ := registry.Lookup(probe.language, probe.version)
	executor := &measurementExecutor{Executor: sandbox.NewRunscExecutor(), tests: tests, warmup: mode == "warmup"}
	service := NewService(cfg, executor, registry)
	result, err := service.Run(ctx, &jobs.Job{
		ID: "measure-" + probe.language + "-" + mode, Language: probe.language,
		LanguageVersion: probe.version, SourceCode: probe.source,
		Limits: jobs.Limits{TimeMS: 8000, MemoryMB: 256, OutputKB: 8},
		Tests:  tests,
	})
	if err == nil && (result.Verdict != "accepted" || result.PassedTests != len(tests)) {
		err = fmt.Errorf("probe returned %s (%d/%d passed): %s %s", result.Verdict, result.PassedTests, len(tests), result.CompileLog, result.Stderr)
	}
	return measurementRun{Language: probe.language, Version: probe.version, Mode: mode, Image: definition.Image, Samples: executor.samples, err: err}
}

func logMeasurements(t *testing.T, run measurementRun) {
	t.Helper()
	if run.err != nil {
		t.Fatal(run.err)
	}
	data, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("RESOURCE_MEASUREMENT %s", data)
}
