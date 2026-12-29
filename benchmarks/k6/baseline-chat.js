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
    http_req_failed: ['rate==0'],
    checks: ['rate==1'],
  },
};

const payload = JSON.stringify({
  model: MODEL,
  stream: false,
  messages: [
    { role: 'user', content: 'Summarize TokenGate gateway overhead benchmark in one sentence.' },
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
    'has X-Gateway-Provider header': (r) => Boolean(r.headers['X-Gateway-Provider']),
    'has completion content': (r) => {
      try {
        const body = r.json();
        return Boolean(body && body.choices && body.choices[0] && body.choices[0].message && body.choices[0].message.content);
      } catch (_) {
        return false;
      }
    },
  });
}
