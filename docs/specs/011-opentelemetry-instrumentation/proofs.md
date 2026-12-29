# OpenTelemetry Instrumentation — Proofs

| Criterion | Test / Proof | Result |
| --- | --- | --- |
| OTEL-01 | `TestOTEL01NoopDefaultAndSafeShutdown` | PASS |
| OTEL-02 | `TestOTEL02ConfigValidationAndExporters` & `TestOTEL02GatewayAndWorkerEnvConfig` | PASS |
| OTEL-03 | `TestOTEL03InMemoryMetricsAndHelpers` | PASS |
| OTEL-04 | `TestOTEL04TraceparentPropagationAndRequestID` | PASS |
| OTEL-05 | `TestOTEL05FallbackCircuitBreakerAndSSEStreamSpansAndMetrics` | PASS |
| OTEL-06 | `TestOTEL06GuardrailRejectionsAndAuthErrors` | PASS |
| OTEL-07 | `TestOTEL07WorkerSpansLinksAndMetrics` | PASS |
| OTEL-08 | `TestOTEL08PrivacyNoLeakInvariant` & full `go test -race -count=1 ./...` | PASS |
