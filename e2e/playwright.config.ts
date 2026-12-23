import { defineConfig, devices } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import path from 'node:path';
import { PYTHON as python } from './tests/helpers';

// The tests start their own backend (fresh SQLite database) and frontend on ports of their own, so a dev server on
// 8000/3000 and its data are never touched; logins come from a real family hub (Admin PIN 1111) on its own port too.
// E2E_PYTHON: the Python with the backend's packages (the converters' test needs it with either backend).
// E2E_BACKEND=go: the Go backend instead of the Python one, from the image E2E_GO_IMAGE names.
// The hub runs from its Docker image (HUB_IMAGE, default ghcr.io/frankandreas/family-hub/backend:latest; `docker pull`
// it for a newer hub), on the host network.
export const BACKEND = 'http://localhost:8100';
export const FRONTEND = 'http://localhost:3100';
export const HUB = 'http://localhost:8120';
const database = path.resolve(__dirname, '.tmp', 'e2e.db');
const hubData = path.resolve(__dirname, '.tmp', 'hub');
const hubImage = process.env.HUB_IMAGE || 'ghcr.io/frankandreas/family-hub/backend:latest';
const hubContainer = 'budget-e2e-hub';
const hubEnv: Record<string, string> = {
    DATABASE_URL: `sqlite:///${hubData}/hub.db`,
    DATA_DIR: hubData,
    INITIAL_ADMIN_PIN: '1111',
    DEFAULT_LANGUAGE: 'en',
    // Plain http in the tests: a Secure cookie would never come back
    COOKIE_INSECURE: '1',
};
const hubCommand = `docker rm -f ${hubContainer} >/dev/null 2>&1; rm -rf "${hubData}" && mkdir -p "${hubData}" && exec docker run --rm `
    + `--name ${hubContainer} --network host --user "$(id -u):$(id -g)" -v "${hubData}:${hubData}" `
    + Object.keys(hubEnv).map(name => `-e ${name} `).join('') + `${hubImage} serve --port 8120`;

// The backend under test, with a fresh database and on port 8100 either way. CI says which one, so that a lost setting
// can't make the Go job test Python
if (process.env.CI && !process.env.E2E_BACKEND) throw new Error('CI: set E2E_BACKEND to python or go');
const backendKind = process.env.E2E_BACKEND || 'python';
const backendEnv: Record<string, string> = {
    HUB_URL: HUB,
    HUB_PUBLIC_URL: HUB,
    DEFAULT_LANGUAGE: 'en',
    // Receipt reading with a fake AI: a fixed Migros receipt, never the real service (issue #56)
    RECEIPT_AI_FAKE: '1',
    INFOMANIAK_AI_TOKEN: 'fake',
    INFOMANIAK_AI_PRODUCT_ID: 'fake',
    // Receipt mails as the Cloudflare Email Worker delivers them (issue #57)
    INBOUND_SECRET: 'e2e-inbound',
};

function pythonBackend() {
    return {
        command: `mkdir -p "${path.dirname(database)}" && rm -f "${database}" && "${python}" -m uvicorn app.main:app --port 8100`,
        cwd: path.resolve(__dirname, '..', 'backend'),
        url: `${BACKEND}/health`,
        env: { DATABASE_URL: `sqlite:///${database}`, ...backendEnv },
        reuseExistingServer: false,
        timeout: 60_000,
    };
}

// As on the NAS, as an unprivileged user other than the image's; the data folder is in memory and empty every time.
// The container gets only the variables named here, none of this machine's. It answers on this machine's 127.0.0.1
// only (as uvicorn does), so it has a network of its own and reaches the hub at this machine's address
function goBackend() {
    const image = process.env.E2E_GO_IMAGE;
    if (!image) throw new Error('E2E_BACKEND=go needs E2E_GO_IMAGE, the image of backend-go to test');
    const env: Record<string, string> = {
        DATABASE_URL: 'sqlite:////app/data/e2e.db',
        ...backendEnv,
        HUB_URL: HUB.replace('localhost', 'host.docker.internal'),
    };
    const container = 'budget-e2e-go';
    // A container left over from a run that was killed still answers on port 8100: Playwright would only say that the
    // port is taken. Asked once, before the servers start (the workers load this file again)
    if (process.env.TEST_WORKER_INDEX === undefined
        && execFileSync('docker', ['ps', '-aq', '--filter', `name=^/?${container}$`]).toString().trim()) {
        throw new Error(`A container ${container} is left over (or another run is going on). Remove it: `
            + `docker rm -f ${container}`);
    }
    return {
        command: `exec docker run --rm --name ${container} -p 127.0.0.1:8100:8100 `
            + `--add-host host.docker.internal:host-gateway `
            + `--user 1031:100 --tmpfs /app/data:uid=1031,gid=100 `
            + Object.keys(env).map(name => `-e ${name} `).join('') + `${image} serve --port 8100`,
        cwd: __dirname,
        url: `${BACKEND}/health`,
        env,
        gracefulShutdown: { signal: 'SIGTERM' as const, timeout: 10_000 },
        reuseExistingServer: false,
        timeout: 60_000,
    };
}

if (backendKind !== 'python' && backendKind !== 'go') throw new Error(`E2E_BACKEND is python or go, not ${backendKind}`);
const backend = backendKind === 'go' ? goBackend() : pythonBackend();

export default defineConfig({
    testDir: './tests',
    globalSetup: './global-setup.ts',
    // One backend and database for all tests; each test works with a parent of its own
    workers: 1,
    retries: process.env.CI ? 1 : 0,
    reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
    use: {
        baseURL: FRONTEND,
        ...devices['Desktop Chrome'],
        viewport: { width: 1280, height: 1000 },
        // The tests find elements by their English texts (one test switches to German itself)
        locale: 'en-US',
        trace: 'retain-on-failure',
        screenshot: 'only-on-failure',
    },
    webServer: [
        {
            // The family hub: people, PINs and the login
            command: hubCommand,
            cwd: __dirname,
            url: `${HUB}/health`,
            env: hubEnv,
            gracefulShutdown: { signal: 'SIGTERM' as const, timeout: 10_000 },
            reuseExistingServer: false,
            timeout: 120_000,
        },
        backend,
        {
            // theme:copy as predev does: the page loads /theme-init.js first
            command: 'npm run theme:copy && npx vite --port 3100 --strictPort',
            cwd: path.resolve(__dirname, '..', 'frontend'),
            url: FRONTEND,
            // Vite forwards /api to the test backend: same origin, so the hub's cookie comes along (as with nginx)
            env: { API_PROXY: BACKEND },
            reuseExistingServer: false,
            timeout: 60_000,
        },
    ],
});
