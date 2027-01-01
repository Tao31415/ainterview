const http = require("node:http");
const { setTimeout: delay } = require("node:timers/promises");

const { locate } = require("./timing.cjs");
const now = () => performance.now();
const samples = [
  { name: "pause", speechMs: [180, 220, 180], backgroundMs: 0 },
  { name: "noise", speechMs: [320], backgroundMs: 1450 },
  { name: "long", speechMs: [320], backgroundMs: 0 },
  { name: "interrupt", speechMs: [320], backgroundMs: 0 },
  { name: "failure", speechMs: [320], backgroundMs: 0 },
];

function provider() {
  const state = { groups: [] };
  const server = http.createServer(async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const header = req.headers["x-baseline-request"];
    const [group, input, frame, replyID, id] = (header ?? "")
      .split("/")
      .map(Number);
    const arrival = { group, input, frame, reply: replyID, id, at: now() };
    const row = header ? locate(state.groups, arrival) : undefined;
    if ((header || state.measuring) && !row) {
      state.unmatched = true;
      return res.writeHead(400).end();
    }
    if (req.url === "/v1/audio/transcriptions") {
      if (row && state.measure) {
        // Only derived lengths of the synthetic input leave the fixture.
        const body = Buffer.concat(chunks);
        const wav = body.indexOf("RIFF");
        if (wav >= 0 && body.toString("ascii", wav + 8, wav + 12) === "WAVE")
          arrival.samples = body.readUInt32LE(wav + 40) / 2;
      }
      if (row) row.asr.push(arrival);
      res.writeHead(200, { "Content-Type": "application/json" });
      return res.end(JSON.stringify({ text: row?.sample ?? "" }));
    }
    const body = JSON.parse(Buffer.concat(chunks));
    if (req.url === "/v1/chat/completions") {
      row?.chat.push(arrival);
      const system = body.messages[0].content;
      let reply = "OK";
      if (system.includes("evaluator")) {
        const marker = "## Question index\n";
        const index = system.includes(marker)
          ? JSON.parse(system.split(marker).at(-1))
          : null;
        const evaluations = index?.questions.map((q) => ({
          session_id: index.session_id,
          question_id: q.question_id,
          name: "depth",
          status: "insufficient_evidence",
          reason: "合成样本仅用于验证评分链路。",
        }));
        reply = JSON.stringify({
          evaluations,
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
      ...arrival,
      ordinal: (row?.requests.length ?? 0) + 1,
      matches:
        body.input ===
        (row?.sample === "long"
          ? "请举例说明。".repeat(
              state.playback !== "sentence"
                ? 30
                : state.duplex &&
                    row.requests.length >= 1 &&
                    row.requests.length <= 7
                  ? 4
                  : 1,
            )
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
    // Keep the same 30 natural pauses and 13.2 s timeline in both arms.
    if (state.measure && row?.sample === "long" && request.matches)
      return res.end(Buffer.concat(Array(request.characters / 6).fill(pcm)));
    if (!interrupt) return res.end(pcm);
    // Leave the HTTP response unfinished while the browser has queued
    // playable audio. A barge-in must cancel both independently.
    const timer = setTimeout(() => res.end(pcm), 3000);
    res.once("close", () => {
      clearTimeout(timer);
      if (!res.writableEnded) request.cancelled = now();
    });
    // In the pulse controls the old sound must also be able to end
    // naturally while HTTP stays open. Drain the final 20 ms Opus frame
    // through the streaming resampler without adding any voiced samples.
    if (["tone", "quiet"].includes(state.groups[group - 1]?.name)) {
      request.tailSilenceMs = 20;
      res.write(Buffer.concat([pcm, Buffer.alloc(48 * request.tailSilenceMs)]));
    } else res.write(pcm);
  });
  return { server, state };
}

// Markers can arrive after a new turn has started, or after its HTTP call.
function mark(state, line) {
  if (line.startsWith("sync ")) {
    state.onSync?.(Number(line.slice(5)));
  } else if (line.startsWith("trace ")) {
    const event = JSON.parse(line.slice(6));
    const row = locate(state.groups, event);
    if (row) row.core.push(event);
    else state.unmatched = true;
  }
}
module.exports = { provider, mark, samples };
