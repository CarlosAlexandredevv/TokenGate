import http from 'k6/http';
import { check } from 'k6';

const BASE_URL = __ENV.BASE_URL || 'http://127.0.0.1:18080';
const API_KEY = __ENV.API_KEY || 'sk-gw-bench-local-key';
const MODEL = __ENV.MODEL || 'gpt-4o-mini';
const VUS = Number(__ENV.VUS || 8);
const DURATION = __ENV.DURATION || '15s';

export const options = {
  vus: VUS,
  duration: DURATION,
  thresholds: {
    http_req_duration: ['p(95)<30'],
    http_req_waiting: ['p(95)<20'],
    http_req_failed: ['rate==0'],
    checks: ['rate==1'],
  },
};

const payload = JSON.stringify({
  model: MODEL,
  stream: true,
  stream_options: { include_usage: true },
  messages: [
    { role: 'user', content: 'Stream a short TokenGate SSE benchmark response.' },
  ],
});

const params = {
  headers: {
    'Content-Type': 'application/json',
    Authorization: `Bearer ${API_KEY}`,
  },
};

export default function () {
  const res = http.post(`${BASE_URL}/v1/chat/completions`, payload, params);

  check(res, {
    'status is 200': (r) => r.status === 200,
    'content-type is text/event-stream': (r) =>
      String(r.headers['Content-Type'] || '').includes('text/event-stream'),
    'stream terminates with [DONE]': (r) =>
      String(r.body || '').includes('data: [DONE]'),
  });
}
