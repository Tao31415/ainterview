// Isolated, equal-duration comparison of negotiated playback and legacy control.
const fs = require("node:fs");
const path = require("node:path");
const { parseArgs } = require("node:util");
const { reviewDuplex } = require("./baseline/duplex.cjs");
const { profiles } = require("./baseline/cases.cjs");

async function main() {
  const {
    values: { out, report, runs },
  } = parseArgs({
    options: {
      out: { type: "string" },
      report: { type: "string" },
      runs: { type: "string" },
    },
  });
  let data;
  if (report && out === undefined && runs === undefined) {
    data = JSON.parse(fs.readFileSync(report, "utf8"));
  } else {
    if (
      !out ||
      report !== undefined ||
      !/^[1-9]\d*$/.test(runs ?? "3") ||
      !Number.isSafeInteger(Number(runs ?? "3"))
    )
      throw Error("请指定 --out <新文件> [--runs 3] 或 --report <记录文件>");
    if (fs.existsSync(out)) throw Error("输出文件已存在");
    fs.mkdirSync(path.dirname(out), { recursive: true });
    const { collect } = require("./baseline/run.cjs");
    const n = Number(runs ?? "3");
    data = { schema: "duplex-1", runs: n };
    for (const duplex of [false, true]) {
      console.log(duplex ? "新版" : "对照");
      data[duplex ? "enabled" : "control"] = {
        sentence: await collect(n, "sentence", null, duplex),
        whole: await collect(n, "whole", profiles[0], duplex),
      };
    }
    fs.writeFileSync(out, `${JSON.stringify(data)}\n`, {
      flag: "wx",
      mode: 0o600,
    });
  }
  for (const result of reviewDuplex(data)) console.log(JSON.stringify(result));
}
main().catch((e) => {
  console.error(e.message);
  process.exitCode = 1;
});
