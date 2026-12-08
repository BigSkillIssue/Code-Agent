// The zod models against the contract: contracts/schemas/{events,messages,plan,ports}/*.json, exported from
// pydantic (validation mode). Ports test_contracts_export.py::test_sixteen_events_and_a_union and
// ::test_discriminators_are_required to the TypeScript side; the other tests of that file check the Python
// exporter and stay in Python.
//
// Expected exports of ts/packages/core/src/models/index.ts (card U10; the tests import them from there).
// A zod schema is a PascalCase constant with a type of the same name (`export const ToolCall = z.object(...)`,
// `export type ToolCall = z.infer<typeof ToolCall>`); keys in Python's field order; wire names stay snake_case;
// plain z.object (unknown keys dropped, neither strict nor loose); `type`/`kind` literals without default.
// "Python's None" is `null` everywhere. The only exported PascalCase z.object schemas are the 46 below that have
// a contract file; base shapes (e.g. the event base) are not exported or are camelCase.
//
// models/messages.ts
//   schemas+types: Role, TextPart, ImagePart, ToolCall, ToolResult, Message, Usage, ToolSpec, Capabilities,
//     ChatRequest, StreamItem   (Message.parts: z.discriminatedUnion("type", [TextPart, ImagePart]))
//   textPart(text: string): TextPart
//   imagePart(mediaType: string, dataB64: string): ImagePart
//   textMessage(role: Role, text: string): Message
//   messageText(message: Message): string            (Message.text(): text parts joined by "\n")
//   addUsage(a: Usage, b: Usage): Usage              (Usage.__add__, returns a new object)
// models/plan.ts
//   schemas+types: Question, TaskSpec, StepStatus, Step, Plan, Todo
// models/plan-graph.ts
//   nextReadyStep(plan: Plan): Step | null
//   readySteps(plan: Plan): Step[]
//   validateGraph(plan: Plan): string[]              (error texts character for character as plan.py)
//   findStep(plan: Plan, stepId: string): Step | null   (Plan.step)
//   checklist(plan: Plan): string
//   MARKS: Record<StepStatus, string>
// models/events.ts
//   schemas+types: GuidelineArea, GuidelineStatus, GuidelineFinding, ReleaseFinding, ModelDelta, ModelDone,
//     ToolStarted, ToolOutput, ToolFinished, TodosUpdated, QuestionAsked, PlanUpdated, StepDone, Compacted,
//     SessionDone, ErrorEvent, AgentMessage, AgentFinished, GuidelineReview, ReleaseReview
//   EVENT_SCHEMAS: the 16 event schemas in the order of Python's EVENT_TYPES (= AnyEvent.json's oneOf)
//   AnyEvent: z.discriminatedUnion("kind", [...16]);  type Event = z.infer<typeof AnyEvent>
//   parseEvent(line: string): Event                  (JSON.parse + AnyEvent.parse; throws ZodError on bad data)
//   Todo (re-exported from plan.ts, as events.Todo in Python)
// models/ports.ts
//   schemas+types: Turn, Conversation, Session, Command, CommandResult, SandboxPolicy, Answer, Approval,
//     PageView, ApplePlatform, AppleAction, AppleIssue, AppleBuildResult, AppleScreen
//   NOTES_CHARS = 8000
// models/errors.ts (class X extends Error, name = "X")
//   SessionNotFoundError(message: string)
//   JobNotFoundError(jobId: string, known: string[])   message = jobId; readonly known
//   BrowserError(message: string, hint = "")            readonly hint
//   AppleBuildError(message: string, hint = "")         readonly hint
// models/port-interfaces.ts (types only, method names camelCase)
//   Store: createSession(projectRoot: string): Promise<Session>; saveSession(session: Session): Promise<void>;
//     loadSession(sessionId: string): Promise<Session>  (rejects with SessionNotFoundError);
//     listSessions(projectRoot: string, limit?: number): Promise<Session[]>;
//     search(projectRoot: string, query: string, limit?: number): Promise<[string, string][]>
//   BoardStore: claim(sessionId, stepId, owner: string): Promise<string>; release(sessionId, stepId): Promise<void>;
//     owners(sessionId: string): Promise<Record<string, string>>
//   EventBus: publish(event: Event): Promise<void>; subscribe(sessionId: string): AsyncIterableIterator<Event>
//     (an async generator function must satisfy it)
//   Executor: run(cmd: Command, policy: SandboxPolicy, background?: boolean,
//       onOutput?: ((text: string) => void) | undefined): Promise<CommandResult>;
//     jobOutput(jobId: string, sinceLine?: number): Promise<CommandResult>; jobStop(jobId: string): Promise<CommandResult>
//   Renderer: show(event: Event): Promise<void>; ask(questions: Question[]): Promise<Answer[]>;
//     approve(call: ToolCall, reason: string): Promise<Approval>
//   Browser: open(url), click(target), type(target, text, submit: boolean), scroll(pixels: number), back(), view():
//     Promise<PageView>; read(): Promise<string>; close(): Promise<void>
//   BrowserFactory: newBrowser(viewport?: readonly [number, number] | undefined): Promise<Browser>; close(): Promise<void>
//   AppleBuilder: build(platform: ApplePlatform, action: AppleAction, scheme?: string | undefined): Promise<AppleBuildResult>;
//     screenshot(platform: ApplePlatform, device?: string | undefined, dark?: boolean): Promise<AppleScreen>;
//     close(): Promise<void>
// models/index.ts re-exports all of the above; src/index.ts re-exports models/index.js (and keeps CORE_PACKAGE).
import { readdirSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { z } from "zod";
import * as core from "../../src/index.js";
import * as models from "../../src/models/index.js";
import { CONTRACTS_DIR, field, isJsonObject, type Json, readJson } from "./json-shape.js";
import { normalizeSchema, objectNodes, topLevelDefaults } from "./schema-normalize.js";

const GROUPS = ["events", "messages", "plan", "ports"] as const;
const SCHEMAS_DIR = join(CONTRACTS_DIR, "schemas");
const EXPORTS: Record<string, unknown> = { ...models };

/** One contract file and the zod schema of the same name. */
interface ContractCase {
  readonly file: string;
  readonly name: string;
  readonly contract: Json;
}

/** Every contract file of the four groups, e.g. `events/ModelDelta.json` with name `ModelDelta`. */
function contractCases(): ContractCase[] {
  return GROUPS.flatMap((group) =>
    readdirSync(join(SCHEMAS_DIR, group))
      .filter((name) => name.endsWith(".json"))
      .sort()
      .map((name) => ({
        file: `${group}/${name}`,
        name: name.replace(/\.json$/, ""),
        contract: readJson(join(SCHEMAS_DIR, group, name)),
      })),
  );
}

const CASES = contractCases();

/** The exported zod schema with this name; fails the test when there is none. */
function zodSchema(name: string): z.ZodType {
  const value = EXPORTS[name];
  if (!(value instanceof z.ZodType)) {
    throw new Error(`src/models/index.ts exports no zod schema named ${name}`);
  }
  return value;
}

/** The JSON Schema zod writes for an exported schema, in input mode (as pydantic's validation mode). */
function zodJson(name: string): Json {
  return z.toJSONSchema(zodSchema(name), { io: "input" }) as Json;
}

/** The `$ref` names of a union's `oneOf`, in order. */
function unionMembers(schema: Json): string[] {
  const oneOf = field(schema, "oneOf");
  if (!Array.isArray(oneOf)) {
    return [];
  }
  return oneOf.map((entry) => String(field(entry, "$ref")).replace("#/$defs/", ""));
}

/** One line per single-value kind/type field that a schema does not list as required. */
function optionalDiscriminators(file: string, schema: Json): string[] {
  const problems: string[] = [];
  for (const [label, node] of objectNodes(schema)) {
    const properties = field(node, "properties");
    const listed = field(node, "required");
    const required = Array.isArray(listed) ? listed : [];
    for (const name of ["kind", "type"]) {
      const prop = field(properties, name);
      if (isJsonObject(prop) && "const" in prop && !required.includes(name)) {
        problems.push(`${file}: ${label}.${name}`);
      }
    }
  }
  return problems;
}

describe("contract files and zod schemas", () => {
  it("finds the 46 contract files of the four groups", () => {
    expect(CASES).toHaveLength(46);
  });

  it("has a zod schema for every contract file", () => {
    const missing = CASES.filter(({ name }) => !(EXPORTS[name] instanceof z.ZodType)).map(({ file }) => file);
    expect(missing).toEqual([]);
  });

  it("has a contract file for every exported zod object", () => {
    const names = new Set(CASES.map(({ name }) => name));
    const orphans = Object.entries(EXPORTS)
      .filter(([name, value]) => /^[A-Z]/.test(name) && value instanceof z.ZodObject)
      .map(([name]) => name)
      .filter((name) => !names.has(name));
    expect(orphans).toEqual([]);
  });

  it.each(CASES)("$file: zod accepts what the contract describes", ({ name, contract }) => {
    expect(normalizeSchema(zodJson(name))).toEqual(normalizeSchema(contract));
  });

  it.each(CASES)("$file: zod has the contract's defaults", ({ name, contract }) => {
    const zodDefaults = topLevelDefaults(zodJson(name));
    for (const [field, value] of Object.entries(topLevelDefaults(contract))) {
      expect(zodDefaults[field], `${name}.${field}`).toEqual(value);
    }
  });
});

describe("events in the contract", () => {
  it("has sixteen events and a union of them, in EVENT_TYPES order", () => {
    // test_sixteen_events_and_a_union
    expect(models.EVENT_SCHEMAS).toHaveLength(16);
    const union = CASES.find(({ file }) => file === "events/AnyEvent.json")?.contract ?? null;
    const members = unionMembers(union);
    expect(members).toHaveLength(16);
    members.forEach((member, index) => {
      expect(
        CASES.some(({ file }) => file === `events/${member}.json`),
        member,
      ).toBe(true);
      expect(models.EVENT_SCHEMAS[index], member).toBe(EXPORTS[member]);
    });
    expect(models.AnyEvent).toBeInstanceOf(z.ZodDiscriminatedUnion);
  });

  it("requires every discriminator, in the contract and in zod", () => {
    // test_discriminators_are_required
    for (const { file, name, contract } of CASES) {
      if (file.startsWith("events/") && !name.endsWith("Finding") && name !== "AnyEvent") {
        expect(field(contract, "required"), file).toContain("kind");
      }
    }
    for (const name of ["TextPart", "ImagePart"]) {
      const contract = CASES.find((c) => c.name === name)?.contract;
      expect(field(contract, "required"), name).toContain("type");
    }
    expect(CASES.flatMap(({ file, contract }) => optionalDiscriminators(file, contract))).toEqual([]);
    expect(CASES.flatMap(({ file, name }) => optionalDiscriminators(`zod ${file}`, zodJson(name)))).toEqual(
      [],
    );
  });
});

describe("package entry", () => {
  it("re-exports the models from @forge/core", () => {
    expect(core.parseEvent).toBe(models.parseEvent);
    expect(core.Message).toBe(models.Message);
    expect(core.Session).toBe(models.Session);
    expect(core.CORE_PACKAGE).toBe("@forge/core");
  });
});
