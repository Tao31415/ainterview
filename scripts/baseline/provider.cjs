const http = require("node:http");
const { setTimeout: delay } = require("node:timers/promises");

const now = () => performance.timeOrigin + performance.now();
const samples = [
  { name: "pause", speechMs: [180, 220, 180], backgroundMs: 0 },
  { name: "noise", speechMs: [320], backgroundMs: 1450 },
  { name: "long", speechMs: [320], backgroundMs: 0 },
  { name: "interrupt", speechMs: [320], backgroundMs: 0 },
  { name: "failure", speechMs: [320], backgroundMs: 0 },
];

function provider() {
  const state = {};
  const server = http.createServer(async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const row = state.row;
    if (req.url === "/v1/audio/transcriptions") {
      if (row) row.asr.push(now());
      res.writeHead(200, { "Content-Type": "application/json" });
      return res.end(JSON.stringify({ text: row?.sample ?? "" }));
    }
    const body = JSON.parse(Buffer.concat(chunks));
    if (req.url === "/v1/chat/completions") {
      const system = body.messages[0].content;
      let reply = "OK";
      if (system.includes("evaluator")) {
        reply = JSON.stringify({
          overall: 80,
          dimensions: [{ name: "depth", score: 80 }],
        });
      } else if (body.messages.length === 1) reply = "请介绍一个项目。";
      else if (row)
        reply = row.sample === "long" ? "请举例说明。".repeat(30) : "请继续。";
      res.writeHead(200, { "Content-Type": "text/event-stream" });
      const delta = (content) =>
        res.write(
          `data: ${JSON.stringify({ choices: [{ delta: { content } }] })}\n\n`,
        );
      if (row?.sample === "long") {
        delta(reply.slice(0, 6));
        await delay(250);
        delta(reply.slice(6));
      } else delta(reply);
      res.end("data: [DONE]\n\n");
      return;
    }
    if (req.url !== "/v1/audio/speech") return res.writeHead(404).end();
    const failure = row?.sample === "failure";
    const interrupt = row?.sample === "interrupt";
    const request = {
      at: now(),
      ordinal: (row?.requests.length ?? 0) + 1,
      matches:
        body.input ===
        (row?.sample === "long"
          ? "请举例说明。".repeat(state.playback === "sentence" ? 1 : 30)
          : "请继续。"),
      status: failure ? 400 : 200,
      characters: Array.from(body.input).length,
    };
    row?.requests.push(request);
    if (failure) return res.writeHead(400).end();
    // Send silence in the first packet so scheduling and delivery cannot
    // accidentally pass for the first rendered sound.
    const pcm = Buffer.alloc(48 * (120 + (interrupt ? 1600 : 320)));
    for (let i = 24 * 120; i < pcm.length / 2; i++)
      pcm.writeInt16LE(Math.round(5000 * Math.sin(i * 0.13)), 2 * i);
    res.writeHead(200, { "Content-Type": "audio/pcm" });
    if (!interrupt) return res.end(pcm);
    // Leave the HTTP response unfinished while the browser has queued
    // playable audio. A barge-in must cancel both independently.
    const timer = setTimeout(() => res.end(pcm), 3000);
    res.once("close", () => {
      clearTimeout(timer);
      if (!res.writableEnded) request.cancelled = now();
    });
    res.write(pcm);
  });
  return { server, state };
}

// These timestamps come from the actual segmenter and completed LLM stream,
// not HTTP arrival or a browser notification after persistence.
function mark(state, line) {
  const match = /^baseline (endpoint|generated) (\d+)$/.exec(line);
  if (match && state.row) state.row[match[1]].push(Number(match[2]) / 1000);
}
module.exports = { provider, mark, samples };
