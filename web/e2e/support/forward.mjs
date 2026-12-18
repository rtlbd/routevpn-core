// Forwards 127.0.0.1:<port> to <host>:<port>, so a browser in the CI
// Playwright container can open the dashboard as http://localhost:<port>:
// WebAuthn needs a secure context whose host is the Relying Party ID, and
// the API's development RP ID is "localhost" (ADR-0043). Test tooling only.
//   node e2e/support/forward.mjs 8080 nginx
import net from "node:net";

const [port, host] = [Number(process.argv[2] ?? 8080), process.argv[3] ?? "nginx"];
net
  .createServer((client) => {
    const upstream = net.connect(port, host);
    client.pipe(upstream).pipe(client);
    const close = () => {
      client.destroy();
      upstream.destroy();
    };
    client.on("error", close);
    upstream.on("error", close);
  })
  .listen(port, "127.0.0.1", () => console.log(`forwarding 127.0.0.1:${port} to ${host}:${port}`));
