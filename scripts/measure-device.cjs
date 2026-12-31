// Offline worksheet for #34. Never start a browser, Core, or provider.
const fs = require("node:fs");
const path = require("node:path");
const { parseArgs } = require("node:util");
const { template, review, ObservationError } = require("./baseline/device.cjs");

const usage = [
  "node scripts/measure-device.cjs --template <新文件> [--runs 3] [--markers <计时目录>]",
  "node scripts/measure-device.cjs --report <双轨记录>",
].join("\n");

// A missing or additional marker can shift every later turn. Only prefill
// unambiguous streams, leaving all manual observations and attestations blank.
function importMarkers(dir, data) {
  for (const { mode, synthesis, groups } of data.captures) {
    for (const [i, group] of groups.entries()) {
      const name = `${mode}-${synthesis}-${i + 1}.log`;
      const file = path.join(dir, name);
      if (!fs.existsSync(file)) throw new ObservationError(`缺少 ${name}`);
      const lines = fs.readFileSync(file, "utf8").trimEnd().split(/\r?\n/);
      let previous = 0;
      const invalid = new ObservationError(
        `${name} 的时点无法逐轮配对，请按原始记录手工核对`,
      );
      if (lines.length !== group.turns.length * 2) throw invalid;
      const next = (kind) => {
        const match = /^baseline (endpoint|generated) (\d+)$/.exec(
          lines.shift(),
        );
        const at = Number(match?.[2]);
        if (match?.[1] !== kind || !Number.isSafeInteger(at) || at <= previous)
          throw invalid;
        previous = at;
        return at;
      };
      for (const turn of group.turns) {
        turn.endpointsUs = [next("endpoint")];
        turn.generatedUs = next("generated");
      }
    }
  }
}

function print({ mode, whole, sentence, changes, issues }) {
  for (const [name, s] of [
    ["整段", whole],
    ["短句", sentence],
  ]) {
    console.log(
      `\n${mode.toUpperCase()} ${name} · 成功 ${s.success}，失败 ${s.failed}，合成请求 ${s.requests}`,
    );
    for (const [label, d] of [
      ["等待", s.wait],
      ["判停", s.endpoint],
      ["打断", s.interrupt],
    ])
      console.log(
        `${label} n=${d.n}，中位数 ${d.median ?? "缺失"} ms，P95 ${d.p95 ?? "缺失"} ms`,
      );
    console.log(
      `误打断 ${s.falseInterrupt}，漏打断 ${s.missed}，提前截断 ${s.early}，旧音频复播 ${s.resumed}`,
    );
    console.log("逐轮请求", s.turns.map((t) => t.requests).join(" "));
    console.log(
      "长回复起播领先全文结束（ms）",
      s.turns
        .filter((t) => t.sample === "long")
        .map((t) => t.leadMs?.toFixed(3) ?? "缺失")
        .join(" "),
    );
    console.log(
      "失败轮次及原因",
      s.turns
        .flatMap((t, i) => (t.ok ? [] : [`${i + 1}(${t.sample}/${t.result})`]))
        .join(" "),
    );
  }
  console.log(mode.toUpperCase(), "短句每轮请求增量", changes.join(" "));
  if (issues.length) console.log(mode.toUpperCase(), issues.join("，"));
}

function main() {
  const {
    values: { template: file, report, runs, markers, help },
  } = parseArgs({
    options: {
      template: { type: "string" },
      report: { type: "string" },
      runs: { type: "string" },
      markers: { type: "string" },
      help: { type: "boolean" },
    },
  });
  if (help) return console.log(usage);
  if (file && report === undefined && /^[1-9]\d*$/.test(runs ?? "3")) {
    const data = template(Number(runs ?? 3));
    if (markers !== undefined) importMarkers(markers, data);
    fs.mkdirSync(path.dirname(file), { recursive: true, mode: 0o700 });
    fs.writeFileSync(file, `${JSON.stringify(data, null, 2)}\n`, {
      flag: "wx",
      mode: 0o600,
    });
    console.log("已生成待填写记录，提速待测。填写方法见 docs/m2-acceptance.md");
    return;
  }
  if (
    !report ||
    file !== undefined ||
    runs !== undefined ||
    markers !== undefined
  )
    throw new ObservationError(usage);
  const channels = review(JSON.parse(fs.readFileSync(report, "utf8")));
  for (const c of channels) print(c);
  if (channels.some((c) => c.incomplete)) {
    console.log("提速待测。有效样本不完整，需复测成对样本。");
    process.exitCode = 2;
  } else if (channels.some((c) => c.issues.length)) {
    console.log("未满足提速条件，保留整段默认值。");
    process.exitCode = 1;
  } else {
    console.log(
      "两条通道的数值符合条件，仍需人工复核实测来源、波形和服务商记录。",
    );
  }
}

try {
  main();
} catch (err) {
  // JSON parse errors, filesystem errors and CLI flags can contain private data.
  const reason =
    err instanceof ObservationError
      ? err.message
      : err.code === "EEXIST"
        ? "文件已存在，请指定新文件"
        : err instanceof SyntaxError
          ? "JSON 格式有误"
          : `请检查路径、参数和文件格式。\n${usage}`;
  console.error(`提速待测。${reason}`);
  process.exitCode = 2;
}
