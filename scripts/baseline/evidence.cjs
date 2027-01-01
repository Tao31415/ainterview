const { samples } = require("./provider.cjs");

// Keep only ordinals, sample ranges and equality checks in the capture.
async function evidence(detail, id) {
  const until = performance.now() + 9000;
  let session;
  do {
    session = await detail(id);
    if (session.score_status !== "scoring") break;
    await new Promise((resolve) => setTimeout(resolve, 30));
  } while (performance.now() < until);
  const { messages = [], review, reports = [], finalization } = session;
  const users = messages.filter((m) => m.role === "user");
  const report = reports[0];
  const position = (mid) => users.findIndex((m) => m.id === mid);
  return {
    original:
      session.session_id === id &&
      reports.length === 1 &&
      report.session_id === id &&
      report.version === 1 &&
      session.score_status === "success" &&
      report.overall === 80,
    complete:
      !!finalization &&
      !finalization.missing?.length &&
      !finalization.pending &&
      !finalization.save_failed,
    answers: users.map((m) => ({
      sample: samples.findIndex((s) => s.name === m.text),
      audio: m.audio,
    })),
    review: review?.answers.map((a) => ({
      answer: position(a.message_id),
      voice: a.source === "voice",
      state: a.state,
      question: review.questions.findIndex((q) => q.id === a.question_id),
    })),
    scored: report?.answer_message_ids?.map(position),
    questions: report?.feedback?.questions.map((q) => ({
      question: review.questions.findIndex((x) => x.id === q.question_id),
      answers: q.answer_message_ids.map(position),
    })),
    pending: report?.feedback?.pending_count,
  };
}

// The fixed mock interviewer asks one opening question. Subsequent prompts
// have no question markers. Compare the final review with the frozen score.
function intact(evidence, index, expected, endpoint, silence) {
  const { frame, through } = endpoint ?? {};
  const { answers, review, scored, questions } = evidence ?? {};
  const { sample, audio } = answers?.[index] ?? {};
  const previous = answers?.[index - 1]?.audio;
  const assignment = review?.[index];
  return (
    evidence?.original === true &&
    evidence.complete === true &&
    evidence.pending === 0 &&
    [answers, review, scored, questions?.[0]?.answers].every(
      (list) => list?.length === expected.length,
    ) &&
    sample === expected[index] &&
    audio?.status === "ready" &&
    Number.isSafeInteger(audio.start_sample) &&
    Number.isSafeInteger(audio.end_sample) &&
    // Each uplink frame contains 20 ms of mono audio in both modes.
    Number.isSafeInteger(frame) &&
    frame > 0 &&
    Number.isSafeInteger(through) &&
    audio.sample_rate === 16000 &&
    audio.start_sample * 50 === (frame - 1) * audio.sample_rate &&
    // The segmenter returns on the last silent packet. The saved interval
    // includes internal pauses but none of this trailing silence.
    audio.end_sample * 50 ===
      (through - Math.ceil(silence / 20)) * audio.sample_rate &&
    audio.start_sample >= (previous?.end_sample ?? 0) &&
    audio.end_sample > audio.start_sample &&
    assignment?.voice === true &&
    assignment.answer === index &&
    assignment.state === "assigned" &&
    questions.length === 1 &&
    assignment.question === 0 &&
    questions[0].question === 0 &&
    questions[0].answers[index] === index &&
    scored[index] === index
  );
}

module.exports = { evidence, intact };
