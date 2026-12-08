// Test helper (no tests here): the sample inputs of tests/test_messages.py as plain JSON objects. They are
// what the Python constructors received, plus the `type`/`kind` discriminator, which TypeScript requires
// when reading (orchestrator's decision 1 for U10); the schemas add every other default.

export const SPEC = {
  goal: "Add a --verbose flag",
  context: "cli.py parses flags with argparse",
  requirements: ["flag sets log level"],
  acceptance_criteria: ["forge --verbose prints debug logs"],
  size: "small",
};

export const QUESTION = {
  text: "Which level?",
  kind: "choice",
  options: ["DEBUG", "INFO"],
  why: "sets noise",
};

export const PLAN = {
  spec: SPEC,
  steps: [{ id: "s1", title: "Add flag", detail: "argparse", check: "pytest" }],
};

export const CALL = { id: "call_1", name: "read_file", arguments: { path: "src/app.py", limit: 10 } };

export const RESULT = {
  call_id: "call_1",
  ok: false,
  text: "error[not_found]: no such file",
  code: "not_found",
};

export const MESSAGE = {
  role: "assistant",
  parts: [{ type: "text", text: "Reading.\nNow." }],
  tool_calls: [CALL],
};

export const USAGE = { input_tokens: 10, output_tokens: 5, cached_tokens: 2, cost_usd: 0.001 };

/** Python's `MESSAGE.model_dump_json()`, byte for byte (no floats in it, so JavaScript writes the same). */
export const MESSAGE_PYTHON_JSON =
  '{"role":"assistant","parts":[{"type":"text","text":"Reading.\\nNow."}],"tool_calls":[{"id":"call_1",' +
  '"name":"read_file","arguments":{"path":"src/app.py","limit":10}}],"tool_result":null,"reasoning":null}';

/** Python's `RESULT.model_dump_json()`. */
export const RESULT_PYTHON_JSON =
  '{"call_id":"call_1","ok":false,"text":"error[not_found]: no such file","spill_path":null,' +
  '"code":"not_found","images":[]}';

/** Python's `USAGE.model_dump_json()`. */
export const USAGE_PYTHON_JSON = '{"input_tokens":10,"output_tokens":5,"cached_tokens":2,"cost_usd":0.001}';

/** Python's `PLAN.model_dump_json()`. */
export const PLAN_PYTHON_JSON =
  '{"spec":{"goal":"Add a --verbose flag","context":"cli.py parses flags with argparse",' +
  '"requirements":["flag sets log level"],"constraints":[],"acceptance_criteria":["forge --verbose prints debug logs"],' +
  '"assumptions":[],"open_questions":[],"size":"small"},"steps":[{"id":"s1","title":"Add flag","detail":"argparse",' +
  '"files":[],"depends_on":[],"check":"pytest","role":"coder","status":"todo","notes":"","attempts":0}],"version":1}';

/** Python's `QUESTION.model_dump_json()`. */
export const QUESTION_PYTHON_JSON =
  '{"text":"Which level?","kind":"choice","options":["DEBUG","INFO"],"default":null,"why":"sets noise"}';
