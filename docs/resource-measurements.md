# Judge resource measurements for efficiency comparisons

This design defines observations and their comparison limits. Product scoring
requires a separate decision backed by measurements on the intended workers.

## Measurement boundaries

| Observation | Boundary | Current coverage |
| --- | --- | --- |
| Compilation | Trusted supervisor wall time for the compiler or adapter process | Recorded separately. Go compilation and Node's adapter compilation are different workloads. Interpreted Python has no compile sandbox. |
| Sandbox launch | Executor clock from the create request through start acknowledgement, with separate timestamps for scheduling and startup where the executor exposes them | The pilot records wall time around the entire executor call. Subtracting supervisor time estimates everything outside that timer, including Docker create/start, report collection, and cleanup. It cannot isolate launch by itself. |
| Test execution | Trusted supervisor wall time from before child start through wait | Includes interpreter or JVM initialization, input decoding, user code, and process shutdown. Container startup and compilation are outside this interval. |
| Peak memory | Lifetime peak of the execution sandbox cgroup | Includes runtime, supervisor, sandbox overhead, input and file cache charges, and tmpfs. Docker reports a cgroup peak where available. The Kubernetes executor does not yet report a lifetime peak. |

Keep these phases separate. The current submission runtime is the sum of
observed per-test runtimes and the submission peak is the maximum of its
per-test peaks. Compare per-test measurements first: partial runs, early
failures, and different test versions can change both aggregates.

For a future measurement record, include the test and fixture version, input
size, language and API version, actual toolchain version, runtime image digest,
executor and sandbox version, worker pool/hardware class, CPU and memory
limits, concurrency band, and measurement schema version. Attribute observations
to a single execution attempt. Store nullable duration and peak values and a
reason for missing measurements, such as timeout before report, missing
cgroup peak, or unsupported backend. A valid duration that rounds to zero in
the current millisecond protocol is still a measurement. Use finer internal
units for short jobs if a later experiment establishes adequate repeatability.

Keep the trusted supervisor and executor as the source of production
measurements. An in-process timer from solution code measures whichever region
that code chooses and is suitable only for controlled probes.

## Repeatable pilot

The opt-in runner probe executes the same integer sum in Go, Python, and
JavaScript/Node. Each test gets a fresh sandbox. Inputs contain 0, 16,384, or
262,144 JSON integers, with 12 runs per size and language in rotating order.
The empty input measures a baseline that includes normal process startup and
the adapter. The larger inputs include JSON decoding and traversal. Compiled
fixtures compile once per job. A second Node run starts two jobs together
under the same per-sandbox limits to observe contention. A separate Node
diagnostic runs the same checksum 16 times in each of five fresh processes,
reporting first and later passes without parsing the input again.
A Python memory control also allocates and touches one byte per 4 KiB page
across 0, 16, or 64 MiB, with six fresh sandboxes per allocation.

Run from a Linux Docker host with the project runtime images and gVisor:

```sh
JUDGE_SANDBOX_INTEGRATION=1 JUDGE_MEASUREMENT_PILOT=1 \
  go test -tags integration ./internal/runner \
  -run '^TestResourceMeasurementPilot$' -count=1 -v -timeout 15m
```

The probe emits one `RESOURCE_MEASUREMENT` JSON record per job. If using fresh
image tags, set `JUDGE_INTEGRATION_GO_IMAGE`, `JUDGE_INTEGRATION_PYTHON_IMAGE`
and `JUDGE_INTEGRATION_NODE_IMAGE` as for the sandbox integration suite.
Record `docker image inspect` IDs, versions from each runtime, `runsc --version`,
CPU model, Docker/kernel versions, cgroup version, and the run conditions
alongside the output before comparing runs.

For each language, size, and concurrency group, report the sample count,
missing count, median and p90 of supervisor time and peak memory, and the
95th percentile of absolute differences between pairs of runs of the same
fixture. Use nearest-rank percentiles and exclude missing observations from
the numerical summaries. The pairwise differences are a descriptive
repeatability check, not independent confidence samples.

## Pilot results

November 29, 2026. AMD Ryzen 7 9800X3D with 16 logical CPUs exposed to WSL 2,
kernel `6.18.58.1-microsoft-standard-WSL2`, Docker 29.10.1 and systemd cgroup v2.
gVisor `release-20261123.1`. Each run sandbox had one CPU of quota and a
256 MiB memory limit. The two-job test shared the same host; it did not
saturate all 16 logical CPUs. The Docker images were built from Judge
`26d5d4c`. The image identifiers below are local image IDs.

| Language / toolchain | Image ID |
| --- | --- |
| Go 1.27.4 (API 1.24) | `sha256:78ae313cfb36b5d05ddf4d52f4d1f55a97f667c4ad6898d66286f5206ce4a652` |
| Python 3.12.16 (API 3.12) | `sha256:654575758befa47b40d33db10d50931b67addbdab5d4cc0efdeeac08621c454a` |
| Node.js 24.22.3 (API node24) | `sha256:f5e01beb1e485ba56f5c04f6903d0a82f3af2290de0cbe0af7690232ef62109f` |

Each measurement cell is **median / p90 / pairwise d95**. No runtime or
memory observations were missing in the completed batches. The first Python
batch was discarded after Docker failed to start one sandbox while setting
the systemd CPU limit. The table uses the complete retry.

| Runtime and mode | Input integers | Runs | Supervisor time (ms) | Sandbox peak (MiB) | Outside supervisor, median (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| Go, serial | 0 | 12 | 15 / 18 / 5 | 15.14 / 15.44 / 1.18 | 794 |
| Go, serial | 16,384 | 12 | 17 / 20 / 5 | 15.64 / 15.90 / 0.81 | 785 |
| Go, serial | 262,144 | 12 | 35 / 40 / 9 | 25.07 / 26.62 / 3.02 | 784 |
| Python, serial | 0 | 12 | 822 / 838 / 100 | 23.66 / 23.89 / 0.64 | 764 |
| Python, serial | 16,384 | 12 | 822 / 856 / 70 | 23.57 / 23.81 / 1.07 | 739 |
| Python, serial | 262,144 | 12 | 869 / 904 / 101 | 23.62 / 23.87 / 0.47 | 755 |
| Node.js, serial | 0 | 12 | 65 / 87 / 32 | 23.00 / 23.52 / 1.57 | 1044 |
| Node.js, serial | 16,384 | 12 | 89 / 116 / 40 | 26.27 / 26.82 / 1.38 | 1062 |
| Node.js, serial | 262,144 | 12 | 254 / 273 / 44 | 47.29 / 47.84 / 1.00 | 1039 |
| Node.js, two jobs | 0 | 24 | 68 / 90 / 31 | 23.17 / 23.78 / 1.22 | 718 |
| Node.js, two jobs | 16,384 | 24 | 98 / 119 / 36 | 26.44 / 26.88 / 1.06 | 844 |
| Node.js, two jobs | 262,144 | 24 | 293 / 322 / 56 | 47.42 / 47.89 / 1.16 | 791 |

- The Go 16,384-element run was only 2 ms above its empty-input median,
  within the 5 ms pairwise spread. At 262,144 elements the Go and Node
  differences exceeded their observed within-cell spread. Python's 47 ms
  median difference was below its 101 ms spread on the largest input.
- Node's largest-input median increased by 39 ms with two jobs, within the
  56 ms spread of the concurrent batch. Executor time outside the supervisor
  was lower in the latter batch, so the direction cannot be attributed to
  contention from this experiment alone.
- In the separate Node warm-up control, first passes ranged from 1,444 to
  21,899 µs and the last-eight-pass medians ranged from 133 to 139 µs across
  five processes. These figures cover the fixed in-process checksum only.
  They cannot isolate JIT activity from other cold-process effects.
- Compilation took 18,027 ms in one Go job and 2,571–2,977 ms in four Node
  jobs. The large difference from per-test times supports keeping compile
  and run separate. These few compilation samples do not establish a
  compilation noise floor.
- Python's array-sum peak stayed near 24 MiB for this fixture. The separate
  touched-page control showed peaks of **18.19 / 18.51 / 0.80 MiB** for no
  allocation, **33.79 / 34.30 / 0.53 MiB** for 16 MiB, and
  **81.73 / 82.97 / 1.48 MiB** for 64 MiB. The cgroup observation can pick
  up substantial allocation differences. Its baseline depends on the
  workload and the runtime, so these results do not establish per-solution
  memory usage in isolation.

## Comparison policy

- Compare accepted results on the same fixture, language, runtime image,
  resource limits, executor, and worker profile. Establish per-language
  baselines with at least a minimal and a realistic fixture for each workload
  class before considering comparisons across implementations.
- Start with a per-metric noise floor equal to the larger of measurement
  resolution and the observed 95th-percentile pairwise difference. Treat
  deltas at or below that floor as indistinguishable. Require the direction
  of a larger difference to reproduce in independent run blocks before
  drawing a conclusion. Do not treat the pilot floor as a production threshold.
- Report the empty-input baseline for context. Subtracting it from a single
  run would mix runtime initialization, adapter behavior, scheduler delays,
  and workload cost.
  Leave cold and warmed runtimes in separate cohorts.
- Missing observations are unavailable for comparison. Do not replace them
  with zero or use censored executions to award an advantage.
- Repeat on representative worker hardware with pinned images, separate
  sampling blocks, varied workloads, and concurrency up to expected capacity.
  Include JVM and .NET warm-up, allocator behavior, and
  Kubernetes peak collection before publishing any efficiency ranking.
