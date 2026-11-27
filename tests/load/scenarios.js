// k6 load scenarios for RouteVPN Core (docs/testing/load-testing.md).
//
// Run inside the compose networks against the API directly, with the state
// written by `harness prepare` and the node side played by `harness agents`:
//
//   k6 run -e STATE=/load/state.json -e API=http://api:8080 tests/load/scenarios.js
//
// Each simulated client sends its own X-Forwarded-For address (trusted from
// the compose networks), so per-IP limits apply per client.
//
// Thresholds (agreed for Phase 7; on a single shared host they show
// regressions, not production capacity): errors < 0.1 %; p95 < 300 ms for
// reads, < 500 ms for writes and connect, < 1.5 s for login and refresh.

import http from 'k6/http';
import { check, sleep } from 'k6';
import { SharedArray } from 'k6/data';
import { Counter, Trend } from 'k6/metrics';
import exec from 'k6/execution';

const API = __ENV.API || 'http://api:8080';
const DURATION = __ENV.DURATION || '3m';
const READ_RATE = parseInt(__ENV.READ_RATE || '40', 10);
const AUTH_RATE = parseInt(__ENV.AUTH_RATE || '3', 10);

const state = JSON.parse(open(__ENV.STATE || '/load/state.json'));
const users = new SharedArray('users', () => state.users);

const activation = new Trend('connect_activation_ms', true);
const notActive = new Counter('connect_not_active');

export const options = {
  setupTimeout: '5m',
  summaryTrendStats: ['avg', 'p(50)', 'p(95)', 'p(99)', 'max'],
  scenarios: {
    reads: {
      executor: 'constant-arrival-rate', exec: 'reads', rate: READ_RATE, timeUnit: '1s',
      duration: DURATION, preAllocatedVUs: 40, maxVUs: 120,
    },
    auth: {
      executor: 'constant-arrival-rate', exec: 'auth', rate: AUTH_RATE, timeUnit: '1s',
      duration: DURATION, preAllocatedVUs: 10, maxVUs: 40,
    },
    // Connect storm: every prepared device connects at once, 30 s in.
    connect: {
      executor: 'per-vu-iterations', exec: 'connect', vus: 50,
      iterations: Math.ceil(users.length / 50), startTime: '30s', maxDuration: '3m',
    },
  },
  thresholds: {
    http_req_failed: ['rate<0.001'],
    'http_req_duration{kind:read}': ['p(95)<300'],
    'http_req_duration{kind:write}': ['p(95)<500'],
    'http_req_duration{kind:auth}': ['p(95)<1500'],
    // Status polling during the connect storm, kept apart from the reads.
    'http_req_duration{kind:poll}': ['p(95)<300'],
    connect_activation_ms: ['p(95)<10000'],
    connect_not_active: ['count==0'],
    checks: ['rate>0.999'],
  },
};

function headers(u, token) {
  const h = { 'Content-Type': 'application/json', 'X-Forwarded-For': u.ip };
  if (token) h.Authorization = `Bearer ${token}`;
  return h;
}

function login(u) {
  const r = http.post(`${API}/api/v1/auth/login`, JSON.stringify({ email: u.email, password: state.password }),
    { headers: headers(u), tags: { kind: 'auth', name: 'POST /auth/login' } });
  check(r, { 'login 200': (x) => x.status === 200 });
  return r.status === 200 ? r.json('data.tokens') : null;
}

// setup signs every customer in once (in batches, each from its own address).
export function setup() {
  const tokens = [];
  for (let i = 0; i < users.length; i += 20) {
    const batch = [];
    for (let j = i; j < Math.min(i + 20, users.length); j++) {
      batch.push(['POST', `${API}/api/v1/auth/login`, JSON.stringify({ email: users[j].email, password: state.password }),
        { headers: headers(users[j]), tags: { kind: 'setup' } }]);
    }
    for (const r of http.batch(batch)) {
      if (r.status !== 200) throw new Error(`setup login: ${r.status} ${r.body}`);
      tokens.push(r.json('data.tokens.access_token'));
    }
  }
  return { tokens };
}

const readPaths = ['/api/v1/profile', '/api/v1/subscriptions/current', '/api/v1/devices', '/api/v1/plans',
  '/api/v1/usage', '/api/v1/notifications', '/api/v1/vpn/servers', '/api/v1/vpn/connections'];

export function reads(data) {
  const i = Math.floor(Math.random() * users.length);
  const path = readPaths[exec.scenario.iterationInTest % readPaths.length];
  const r = http.get(`${API}${path}`, { headers: headers(users[i], data.tokens[i]), tags: { kind: 'read', name: `GET ${path}` } });
  check(r, { 'read 200': (x) => x.status === 200 });
}

export function auth() {
  const u = users[Math.floor(Math.random() * users.length)];
  const t = login(u);
  if (!t) return;
  const r = http.post(`${API}/api/v1/auth/refresh`, JSON.stringify({ refresh_token: t.refresh_token }),
    { headers: headers(u), tags: { kind: 'auth', name: 'POST /auth/refresh' } });
  check(r, { 'refresh 200': (x) => x.status === 200 });
}

export function connect(data) {
  // Unique per iteration of this scenario: every device connects once.
  const i = exec.scenario.iterationInTest;
  if (i >= users.length) return;
  const u = users[i];
  const h = headers(u, data.tokens[i]);
  const start = Date.now();
  const r = http.post(`${API}/api/v1/vpn/connect`, JSON.stringify({ device_id: u.device_id, region_code: state.region }),
    { headers: h, tags: { kind: 'write', name: 'POST /vpn/connect' } });
  if (!check(r, { 'connect 201': (x) => x.status === 201 || x.status === 200 })) {
    notActive.add(1);
    return;
  }
  const id = r.json('data.id');
  for (let n = 0; n < 120; n++) {
    const c = http.get(`${API}/api/v1/vpn/connections/${id}`, { headers: h, tags: { kind: 'poll', name: 'GET /vpn/connections/{id}' } });
    if (c.status === 200 && c.json('data.status') === 'active') {
      activation.add(Date.now() - start);
      check(c, { 'configuration without private key': (x) => !x.body.includes('PrivateKey') });
      return;
    }
    sleep(0.25);
  }
  notActive.add(1);
}
