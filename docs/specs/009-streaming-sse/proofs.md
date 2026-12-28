# Streaming SSE — Proofs

| Criterion | Test / Proof | Result |
| --- | --- | --- |
| SSE-01 | `TestStreamingSSE/SSE-01_and_SSE-03_...` & `TestStreamingSSE/SSE-01_and_SSE-10_...` | PASS |
| SSE-02 | `TestChatCompletionsValidation/stream_options_without_stream` & `TestStreamingSSE/SSE-01_and_SSE-03_...` | PASS |
| SSE-03 | `TestStreamingSSE/SSE-01_and_SSE-03_...` | PASS |
| SSE-04 | `TestOpenAICompatibleStream/*` & `TestMockChatCompletionStream/*` | PASS |
| SSE-05 | `TestExecuteStreamFallbackAndBreaker/SSE-05_*` & `TestStreamingSSE/SSE-05_and_SSE-06_...` | PASS |
| SSE-06 | `TestStreamingSSE/SSE-05_and_SSE-06_...` | PASS |
| SSE-07 | `TestExecuteStreamFallbackAndBreaker/SSE-07_and_SSE-08_...` & `TestStreamingSSE/SSE-07_...` | PASS |
| SSE-08 | `TestExecuteStreamFallbackAndBreaker/SSE-07_and_SSE-08_...` & `TestStreamingSSE/SSE-08_...` | PASS |
| SSE-09 | `TestStreamingSSE/SSE-09_and_SSE-12_...` | PASS |
| SSE-10 | `TestStreamingSSE/SSE-01_and_SSE-10_...` & `TestStreamingSSE/SSE-10_...` | PASS |
| SSE-11 | `TestStreamingSSE/SSE-11_...` & `TestMockChatCompletionStream/...` (`-race`) | PASS |
| SSE-12 | `TestStreamingSSE/SSE-09_and_SSE-12_...` & `TestStreamingSSE/SSE-01_and_SSE-10_...` | PASS |
