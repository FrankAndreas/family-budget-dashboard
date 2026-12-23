import { request } from '@playwright/test';

// Runs once the servers are up: says which backend answers on port 8100, and stops the run if it isn't the one asked
// for (E2E_BACKEND), so a mistake in the setup can't test Python twice and call it Go. They differ in two ways: uvicorn
// names itself in the Server header, and only the Go backend ends its JSON with a line break.
export default async function globalSetup() {
    const asked = process.env.E2E_BACKEND || 'python';
    const context = await request.newContext();
    try {
        const response = await context.get('http://localhost:8100/health');
        const server = response.headers()['server'] ?? '';
        const lineBreak = (await response.text()).endsWith('\n');
        const found = server === 'uvicorn' && !lineBreak ? 'python' : !server && lineBreak ? 'go' : 'unknown';
        console.log(`Backend under test: ${found} (asked for: ${asked})`);
        if (found !== asked) {
            throw new Error(`E2E_BACKEND asks for the ${asked} backend, but the one on port 8100 is ${found} `
                + `(Server header: "${server}", answer ends with a line break: ${lineBreak})`);
        }
    } finally {
        await context.dispose();
    }
}
