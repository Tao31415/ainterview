const fs = require("node:fs");
const path = require("node:path");
const { parseArgs } = require("node:util");
const { summarize, compare } = require("./baseline/report.cjs");

function print(summary, label = "整段合成") {
  console.log(label, "· 本机模拟，实机、真实服务商与提速待测");
  for (const s of summary) {
    console.log(
      `\n${s.mode.toUpperCase()}   共 ${s.total} 轮，成功 ${s.success}，失败 ${s.failed}（含预设合成失败），异常 ${s.invalid}，缺失观测 ${s.missing}`,
    );
    for (const [name, d] of [
      ["等待", s.wait],
      ["判停", s.endpoint],
      ["打断", s.interrupt],
    ])
      console.log(
        `${name}   n=${d.n}，中位数 ${d.median ?? "缺失"} ms，P95 ${d.p95 ?? "缺失"} ms`,
      );
    console.log(
      `误打断 ${s.falseInterrupt}，漏打断 ${s.missed}，提前截断 ${s.early}，旧音频复播 ${s.resumed}`,
    );
    console.log(
      `合成请求共 ${s.requests} 次，各轮 ${s.turns.map((t) => t.requests).join(" ")}`,
    );
    for (const t of s.turns)
      if (t.issues.length)
        console.error(`第 ${t.group} 组 ${t.sample}   ${t.issues.join(", ")}`);
  }
}

async function main() {
  const {
    values: { runs, out, report, help, compare: paired },
  } = parseArgs({
    options: {
      compare: { type: "boolean" },
      runs: { type: "string" },
      out: { type: "string" },
      report: { type: "string" },
      help: { type: "boolean" },
    },
  });
  if (help) {
    console.log(
      "node scripts/measure-baseline.cjs [--compare] [--runs 3] [--out data/baseline.json]\nnode scripts/measure-baseline.cjs --report <JSON 文件>",
    );
    return;
  }
  if (
    report !== undefined &&
    (runs !== undefined || out !== undefined || paired)
  )
    throw Error("复算时只传 --report 和文件路径");
  if (
    runs !== undefined &&
    (!/^[1-9]\d*$/.test(runs) || !Number.isSafeInteger(Number(runs)))
  )
    throw Error("--runs 需要正整数");
  let data;
  if (report !== undefined) {
    data = JSON.parse(fs.readFileSync(report, "utf8"));
  } else {
    const file = out ?? `data/baseline-${Date.now()}.json`;
    if (fs.existsSync(file)) throw Error("文件已存在，请为 --out 指定新路径");
    fs.mkdirSync(path.dirname(file), { recursive: true });
    const { collect } = require("./baseline/run.cjs");
    const n = Number(runs ?? 3);
    const whole = await collect(n);
    data = paired
      ? { schema: 2, whole, sentence: await collect(n, "sentence") }
      : whole;
    data.summary = paired ? compare(data) : summarize(data);
    fs.writeFileSync(file, `${JSON.stringify(data, null, 2)}\n`, {
      flag: "wx",
      mode: 0o600,
    });
    console.log("逐轮记录", file);
  }
  if (data.schema === 2) {
    const result = compare(data);
    print(result.whole);
    print(result.sentence, "短句合成");
    for (const { mode, requests } of result.changes)
      console.log(mode.toUpperCase(), "短句每轮请求增量", requests.join(" "));
    if ([...result.whole, ...result.sentence].some((s) => s.invalid))
      process.exitCode = 1;
  } else {
    const summary = summarize(data);
    print(summary, data.synthesis === "sentence" ? "短句合成" : "整段合成");
    if (summary.some((s) => s.invalid)) process.exitCode = 1;
  }
}
main().catch((err) => {
  console.error(err.message);
  process.exitCode = 1;
});
