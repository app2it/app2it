// app2it binary launcher (DECISIONS.md D59). Web Functions run Node 24 only,
// so this file starts the project's linux-arm64 binary, which must listen on
// 0.0.0.0:$PORT, and finishes importing once that port accepts connections.
import { spawn } from 'node:child_process';
import { readFile } from 'node:fs/promises';
import { connect } from 'node:net';
import { fileURLToPath } from 'node:url';

const config = JSON.parse(await readFile(new URL('./runtime.json', import.meta.url), 'utf8'));
const binary = fileURLToPath(new URL('../' + config.binary, import.meta.url));
const port = Number(process.env.PORT || 3000);

const child = spawn(binary, config.args || [], { stdio: 'inherit', env: process.env });
child.on('error', (err) => { console.error(`app2it: could not start ${config.binary}: ${err.message}`); process.exit(1); });
child.on('exit', (code, signal) => {
  console.error(`app2it: ${config.binary} exited (${signal || code})`);
  process.exit(code ?? 1);
});
for (const signal of ['SIGTERM', 'SIGINT']) process.on(signal, () => child.kill(signal));

const open = () => new Promise((resolve) => {
  const socket = connect(port, '127.0.0.1');
  socket.once('connect', () => { socket.destroy(); resolve(true); });
  socket.once('error', () => resolve(false));
});
const deadline = Date.now() + 8500; // the runtime allows about 9 seconds
while (!(await open())) {
  if (Date.now() > deadline) {
    console.error(`app2it: ${config.binary} did not listen on port ${port} within 8.5s`);
    process.exit(1);
  }
  await new Promise((r) => setTimeout(r, 25));
}
