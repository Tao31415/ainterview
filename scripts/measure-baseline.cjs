const fs = require("node:fs");
const path = require("node:path");
const { parseArgs } = require("node:util");
const { reviewCases } = require("./baseline/cases.cjs");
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
      ...(s.clockError
        ? [
            ["写录音前至检测起音", s.appendToOnset],
            ["判停至识别返回", s.recognition],
            ["识别返回至发布", s.publish],
            ["发布至全文生成", s.generation],
            ["跨进程校准误差估计", s.clockError],
            ["音频原点相对首轮偏移量", s.originChange],
          ]
        : []),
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
    if (s.clockError) {
      console.log(
        `起音 ${s.onsets}，通知 ${s.notifications}，有声打断 ${s.stopped}，超时 ${s.timeouts}，跨时钟先后不确定 ${s.uncertain} 次`,
      );
      console.log(
        `原场转录、录音与评分一致 ${s.evidenceOK} 场，长回复首个播放回执前的合成请求中位数 ${s.beforeFirstAck.median ?? "缺失"} 次`,
      );
    }
    for (const t of s.turns)
      if (t.issues.length)
        console.error(`第 ${t.group} 组 ${t.sample}   ${t.issues.join(", ")}`);
  }
}

async function main() {
  const {
    values: { runs, out, report, help, cases, compare: paired },
  } = parseArgs({
    options: {
      cases: { type: "boolean" },
      compare: { type: "boolean" },
      runs: { type: "string" },
      out: { type: "string" },
      report: { type: "string" },
      help: { type: "boolean" },
    },
  });
  if (help) {
    console.log(
      "node scripts/measure-baseline.cjs [--compare | --cases] [--runs 3] [--out data/baseline.json]\nnode scripts/measure-baseline.cjs --report <JSON 文件>",
    );
    return;
  }
  if (cases && paired) throw Error("--cases 与 --compare 分开运行");
  if (
    report !== undefined &&
    (runs !== undefined || out !== undefined || paired || cases)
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
    const { collect, counterexamples } = require("./baseline/run.cjs");
    const n = Number(runs ?? 3);
    if (cases) data = await counterexamples(n);
    else {
      const whole = await collect(n);
      data = paired
        ? { schema: 4, whole, sentence: await collect(n, "sentence") }
        : whole;
    }
    // Preserve raw evidence even if validation rejects the whole capture.
    try {
      data.summary = cases
        ? reviewCases(data)
        : paired
          ? compare(data)
          : summarize(data);
    } finally {
      fs.writeFileSync(file, `${JSON.stringify(data, null, 2)}\n`, {
        flag: "wx",
        mode: 0o600,
      });
      console.log("逐轮记录", file);
    }
  }
  if (data.schema === "loopback-cases-1") {
    for (const { mode, silence, results, invalid } of reviewCases(data)) {
      console.log(
        `${mode.toUpperCase()} 判停 ${silence} ms，${results.length} 场对照，偏离预期 ${invalid} 场，跨时钟先后不确定 ${results.reduce((n, r) => n + r.uncertain, 0)} 次`,
      );
      for (const r of results)
        console.log(
          `第 ${r.group} 场 ${r.name}，起音通知 ${r.notices}，识别 ${r.asr}，${r.early !== undefined ? `提前截断 ${r.early}` : `取消旧合成 ${Number(r.aborted)}，停声等待 ${r.stopMs?.toFixed(3) ?? "不适用"} ms`}`,
          `校准误差估计 ${r.clockErrorMs?.toFixed(3) ?? "缺失"} ms`,
          r.issues.join(", "),
        );
      if (invalid) process.exitCode = 1;
    }
  } else if (data.schema === 2 || data.schema === 4) {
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
