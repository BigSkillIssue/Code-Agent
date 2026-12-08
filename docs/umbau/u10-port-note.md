# Port-Notiz U10: Datenmodelle mit zod

Quelle: Python-Stand `/home/user/u10` (Commit d87e0da). Es gibt in den U10-Modellen weder `field_validator` noch `model_validator`, kein `ge`/`max_length`, kein `ConfigDict`, keine Aliase, keine berechneten Felder und kein `exclude_none`. Pydantic-Standard gilt also überall: `extra="ignore"`, nicht frozen, kein `populate_by_name`.
Das heißt für TS: normales `z.object` (unbekannte Schlüssel werden verworfen), nicht `.strict()`, nicht `.loose()`. Alte Sitzungsdateien mit Zusatzfeldern müssen lesbar bleiben.
Alle Namen auf dem Draht sind snake_case und bleiben es (`session_id`, `data_b64`, `depends_on`, `tool_calls`, ...).
`zod` steht in der AGENTS-Tabelle, fehlt aber noch in `ts/packages/core/package.json`. Das ist ein Eintrag in `dependencies` plus `package-lock.json`. Ein JSON-Schema-Validator wie Ajv steht nicht in der Tabelle, also keinen verwenden.

## 1. Modelle (P = Pflicht; Default in Klammern; Feldreihenfolge wie Python)

**messages** (`providers/base.py`)
- `TextPart`: `type`="text" (Literal, Default; im Schema `required`), `text` str P.
- `ImagePart`: `type`="image", `media_type` str P, `data_b64` str P.
- `ToolCall`: `id` P, `name` P, `arguments` `dict[str,Any]` P, also `z.record(z.string(), z.unknown())`.
- `ToolResult`: `call_id` P, `ok` bool P, `text` P, `spill_path` str|null (null), `code` str|null (null), `images` list[ImagePart] ([]).
- `Message`: `role` P (`system|user|assistant|tool`), `parts` list[TextPart|ImagePart] (default_factory leer), `tool_calls` (leer), `tool_result` ToolResult|null (null), `reasoning` str|null (null).
  - Methode `text()`: Text-Parts mit "\n" verbinden, Bild-Parts auslassen.
  - Ein Message-Objekt ohne `parts` ist gültig, und das Schema nennt dafür keinen `default`, weil es `default_factory` ist (nur `required: ["role"]`).
- `Usage`: `input_tokens` int (0), `output_tokens` (0), `cached_tokens` (0), `cost_usd` float (0.0). `__add__` addiert alle vier Felder.
- `text_message(role, text)` ist ein Hilfsbau für `Message(role, parts=[TextPart(text)])`.
- `ToolSpec`: `name`, `description`, `parameters` (`dict[str,Any]`), alle P.
- `Capabilities` (alles optional): `context_window` int (32000), `max_output` int (4096), `tools` bool (true), `parallel_tools`, `vision`, `reasoning`, `prompt_cache`, `web_search` je false, `cost_in` float (0.0), `cost_out` float (0.0).
- `ChatRequest`: `model` P, `system` P, `messages` list[Message] P, `tools` list[ToolSpec] ([]), `max_output` int|null, `temperature` float|null, `reasoning_effort` `low|medium|high`|null, `json_schema` `dict`|null (alle null).
- `StreamItem`: `delta` str (""), `tool_call` ToolCall|null, `done` Message|null, `usage` Usage|null. Es gibt kein Pflichtfeld, `required` fehlt im Schema.

**events** (`events.py`). Basis `Event` ohne eigene Schemadatei: `session_id` str P, `agent_id` str ("main"), `ts` float P. Dazu `kind` als Literal mit Default (im Schema `required`).
- `model_delta`: `text`.
- `model_done`: `message: Message`, `usage: Usage`.
- `tool_started`: `call: ToolCall`.
- `tool_output`: `call_id`, `text`.
- `todos_updated`: `todos: list[Todo]`.
- `tool_finished`: `result: ToolResult`.
- `question` (Klasse `QuestionAsked`!): `questions: list[Question]`.
- `plan_updated`: `plan: Plan`.
- `step_done`: `step_id`, `ok`.
- `compacted`: `level`, `tokens_before`, `tokens_after` (alle int).
- `session_done`: `ok`, `report`.
- `error` (Klasse `ErrorEvent`!): `message`.
- `agent_message`: `to`, `summary`, `text`.
- `agent_finished`: `role`, `status`, `report`.
- `guideline_review`: `stage` `prompt|plan|product|listing` P, `verdict` P, `summary` P, `findings` (leer), `sources` (leer), `error` ("").
- `release_review`: `stage` `prompt|plan|product` P, `verdict` P, `summary` P, `findings` (leer), `areas` (leer), `error` ("").
- `GuidelineFinding`: `area` (`safety|performance|business|design|legal|hig`) P, `status` (`ok|concern|violation`) P, `guideline` (""), `reason` P, `fix` ("").
- `ReleaseFinding`: `area` str frei P, `status` P, `rule` (""), `reason` P, `fix` ("").
- `Todo` wird von `events.py` re-exportiert (die Tests nutzen `events.Todo`). In TS also aus `models/events` mit exportieren.
- Reihenfolge in `model_dump_json`: `session_id, agent_id, ts, kind, <eigene Felder>`. Alle Defaults und alle `null` werden mit ausgegeben.
- Die goldenen Dateien haben sortierte Schlüssel, die Reihenfolge geht dort also nicht ein. Sie zählt nur für Prompts mit `model_dump_json(indent=2)` und für Sitzungsdateien (U32 und der Store-Port).
- Deshalb die Schlüssel in der zod-Form in Python-Reihenfolge schreiben, denn zod gibt die Schlüssel in Form-Reihenfolge aus.
- `EVENT_TYPES` (16 Klassen, feste Reihenfolge) und `AnyEvent` (Diskriminator `kind`) übernehmen. `AnyEvent.json` hat `oneOf` mit 16 Einträgen.

**plan** (`plan.py`, `todos.py`)
- `Question`: `text` P, `kind` (`choice|multi|text|confirm`) P, `options` list[str] ([]), `default` str|null (null), `why` P. Der Kommentar "2–6 Optionen" ist nicht erzwungen.
- `TaskSpec`: `goal`, `context`, `requirements` list[str] (P), `constraints` ([]), `acceptance_criteria` P, `assumptions` ([]), `open_questions` list[Question] ([]), `size` (`trivial|small|medium|large`) P. "Mindestens 1" ist nur ein Kommentar.
- `Step`: `id`, `title`, `detail`, `check` je P; `files` ([]), `depends_on` ([]), `role` ("coder"), `status` (`todo|doing|done|failed|skipped`, "todo"), `notes` (""), `attempts` int (0).
- `Plan`: `spec` P, `steps` P, `version` int (1).
- `Todo`: `content` P, `status` (`pending|in_progress|completed`) P, `active_form` ("").

**ports** (`ports.py`)
- `Turn`: `prompt`, `result` P; `files` ([]), `ok` (true), `ts` float (0.0).
- `Conversation`: `notes` (""), `turns` ([]). `NOTES_CHARS = 8_000` ist eine Konstante und wird nicht erzwungen.
- `Session`: `id`, `project_root`, `created_at` float, `status` (`active|waiting|done|failed|cancelled`) P; `spec` TaskSpec|null, `plan` Plan|null (null); `messages` ([]), `summary` (""), `conversation` (neues `Conversation()`).
- `Command`: `cwd` P; `argv` list[str]|null, `script` str|null (null), `shell` (`bash|powershell|none`, "none"), `timeout_s` float (120), `env` dict[str,str] ({}).
- `CommandResult`: `exit_code` int|null, `stdout`, `stderr` P (`exit_code` ist Pflicht, aber nullable, nicht optional); `timed_out`, `sandbox_denied` (false), `job_id` str|null, `cwd` str|null, `pid` int|null, `elapsed_s` float|null, `total_lines` int|null (null).
- `SandboxPolicy`: `mode` (`read-only|workspace-write|full-access`, "workspace-write"), `writable_roots` ([]), `network` (false). Es gibt kein Pflichtfeld.
- `Answer`: `question_index` int, `values` list[str], beide P.
- `Approval`: `allow` P; `remember` (false), `feedback` ("").
- `PageView`: `url`, `title` P; `image` ImagePart|null.
- `AppleIssue`: `severity` (`error|warning`), `message` P; `file` (""), `line` int (0).
- `AppleBuildResult`: `ok`, `platform` (`ios|ipados|macos|watchos`), `action` (`build|test|archive`), `scheme` P; `issues` ([]), `tests_run` (0), `tests_failed` (0), `log_tail` (""), `artifact` ("").
- `AppleScreen`: `platform`, `device`, `dark`, `image: ImagePart`, alle P.
- Fehlerklassen:
  - `SessionNotFoundError` (LookupError).
  - `JobNotFoundError(job_id, known: list[str])`: `str(e)` ist die `job_id`, dazu das Attribut `.known`.
  - `BrowserError(message, hint="")` und `AppleBuildError(message, hint="")`: Attribut `.hint`.
  - In TS jeweils `class X extends Error` mit gesetztem `name`.

## 2. Parser und Fehler
- `parse_event(line)` ist `TypeAdapter(AnyEvent).validate_json`.
  - Unbekannter oder fehlender `kind` wirft `ValidationError` (Unterklasse von `ValueError`).
  - Fehlende Pflichtfelder werfen ebenfalls.
  - Zusatzfelder werden still verworfen.
  - Ungültiges JSON wirft auch `ValidationError`.
  - Auch `kind` ohne Wert wirft, denn der Diskriminator wird nicht aus dem Default ergänzt.
- Kein Test prüft einen Fehlertext. `test_unknown_event_kind_is_rejected` verlangt nur `pytest.raises(ValueError)`.
- TS: `parseEvent(line: string): Event` mit `JSON.parse` und `AnyEvent.parse`. Der Test prüft `toThrow()` und für den Diskriminator höchstens den Issue-Pfad `["kind"]`.
- `JSON.parse` wirft `SyntaxError`, nicht `ZodError`. Das ist erlaubt, wenn der Test nur `toThrow()` sagt.
- Die Formate "`a.b: msg`" liegen in `structured.parse_as` ("the JSON does not match the schema: ...") und in `tools._parse_args` ("invalid arguments: ..."). Beide gehören zu Strukturantworten bzw. U18 (Werkzeug-Rahmen), nicht zu U10.

## 3. Tests
**Nach U10 portieren**
- `tests/test_messages.py`:
  - `test_message_models_round_trip` (9 Fälle: TextPart, ImagePart, ToolCall, ToolResult ×2, Message ×3, Usage).
  - `test_event_is_one_json_line_and_parses_back` (16 Fälle, einer je Ereignis).
  - `test_every_event_kind_is_unique` (16 Kinds, `EVENT_TYPES` hat 16 Einträge).
  - `test_tool_call_message_survives_round_trip_unchanged`.
  - `test_message_text_joins_text_parts`.
  - `test_usage_adds_up` (Summe 0.501 mit `toBeCloseTo`).
  - `test_unknown_event_kind_is_rejected`.
- `tests/test_ports.py`:
  - `test_port_models_have_contract_defaults` (Command, CommandResult, SandboxPolicy, Session).
  - Der Teil von `test_store_missing_session_raises`, der nur die Klasse betrifft (`instanceof Error`/Name).
- `tests/test_plan.py`: alle 7 Tests (siehe Entscheidung unten).
- Neu für TS:
  - Vertragsprüfung gegen `contracts/schemas`, mit den Inhalten von `test_contracts_export.py::test_sixteen_events_and_a_union` und `::test_discriminators_are_required`.
  - Goldene Ereignisse parsen: `contracts/golden/{runs,evals}/*.json` → `events[]`. Sie decken nur 6 Kinds ab (model_delta 1271, model_done 141, tool_started/finished 97, session_done 36, tool_output 4). Jedes Ereignis durch `parseEvent` und wieder ausgeben, dann Gleichheit prüfen.
  - Ein Session-Test mit Python-JSON (Zusatzfeld wird verworfen, `conversation` fehlt → Default).
  - Ein Test, dass zwei Parses keine gemeinsamen Default-Arrays teilen (Python-Gegenstück: `test_store_round_trip_is_a_copy`).

**Auslassen, weil nur Pydantic-intern oder Python-Werkzeug**
- `test_contracts_export.py::test_schemas_are_current`, `::test_export_is_deterministic_and_clean`, `::test_index_lists_every_file`, `::test_validation_and_serialization_schemas_agree` und `::test_every_tool_has_a_file`. Sie prüfen den Python-Exporter.
- `tests/test_apple_listing.py` (`ValidationError` von `StoreListing`) gehört zu U32 und den Apple-Karten.

**Gehört in spätere Karten**
- `test_ports.py`: die Tests zu MemoryBus und MemoryStore (`test_publish_subscribe_keeps_order` bis `test_search_finds_messages_and_summaries`) gehören zu den lokalen Implementierungen (`@forge/local`).
- `test_executor_conformance`, `test_browser*`, `test_xcode_builder`/`test_apple_tools` prüfen `JobNotFoundError`, `BrowserError`, `AppleBuildError` in ihren Implementierungen.
- `test_todos.py` prüft `todo_write`, `todo_problems`, `todo_lines` und die Renderer (U18 bzw. Renderer-Karte). Das Todo-Modell selbst hat nur den Rundlauf in `test_messages.py`.
- `tests/contract/test_provider_contract.py` und `cost_usd(usage, caps)` gehören zu den Provider-Karten.

**Entscheidung zu den Plan-Funktionen**
- `next_ready_step`, `ready_steps`, `validate_graph`, `step`, `_find_cycle` und `checklist` samt `MARKS` sind reine Funktionen ohne Abhängigkeiten, und ihr Test ist die ganze Datei `test_plan.py`. Empfehlung: in U10 portieren, als eigene Datei `models/plan-graph.ts`. Die Aufrufer sind U32, Board, Team, Compress und Commands.
- Die Fehlertexte müssen zeichengleich sein: "duplicate step id s1", "s2 depends on unknown step s9", "s3 has no check", "s1 depends on itself", "dependency cycle: s4 -> s5 -> s4".
- `checklist`: `"[x] s1 do s1\n[>] s2 do s2 (after s1)"`, und bei `skipped`/`failed` mit Notiz ein Suffix `" (failed: notiz)"`.
- Die Methoden werden freie Funktionen, weil zod-Objekte reine Daten sind: `messageText(m)`, `addUsage(a, b)`, `textMessage(role, text)`, `nextReadyStep(plan)` usw.
- Zurückstellen (kein U10-Test): `todo_problems`, `todo_lines`, `MAX_TODOS` (an `todo_write`/Renderer), `cost_usd`, `Provider`, `ProviderError`, `ErrorKind`, `RETRYABLE`.

## 4. Stolperstellen
- `ts` und andere Zeiten sind float-Sekunden (`time.time()`). Das ist `z.number()`, in TS `Date.now()/1000`; kein `z.date()` und kein `z.int()`. Es gibt keine datetime- und keine bytes-Felder, Bilder sind Base64-Strings. Die goldenen Dateien setzen `ts` auf `0`.
- Echte Ints (`z.int()`/`z.number().int()`): `tokens_*`, `level`, `attempts`, `version`, `line`, `pid`, `exit_code`, `question_index`, `total_lines`, `*_tokens`, `context_window`, `max_output`, `tests_*`. Alles andere ist `z.number()`, auch `timeout_s` (Default `120`).
- Ausgabe von Zahlen: Python schreibt `0.0` und `1e-05`, JS schreibt `0` und `0.00001`. Beim Vergleich geparstes JSON vergleichen, nicht Zeichenketten.
  - `ToolCall.arguments` kann `1.0` enthalten. Das wird in JS zu `1`, und Ints über 2^53 verlieren Genauigkeit. Das nur dokumentieren.
- Diskriminator mit Default: Python ergänzt `kind`/`type` beim Bauen, der Vertrag verlangt sie beim Lesen (README).
  - In TS `z.literal("model_delta")` ohne `.default` (Pflicht beim Lesen). Beim Bauen helfen kleine Bauhelfer wie `textPart(text)` oder `z.input`.
  - Das ist kleiner als Python: dort akzeptiert `Message` auch Teile ohne `type`, denn die Vereinigung ist ungetaggt.
  - Mit `z.discriminatedUnion("type", [...])` für `parts` weicht TS bewusst ab. Offene Frage an den Orchestrator: streng (Vertrag) oder tolerant wie Python? Empfehlung: streng, Python schreibt immer `type`.
- `exactOptionalPropertyTypes`:
  - `x.nullable().default(null)` und `.default([])` liefern in `z.infer` (Ausgabe) ein vorhandenes Feld, in `z.input` ein optionales (`?: T | undefined`).
  - Kein `.optional()` für Python-`None`-Felder verwenden: Python gibt `null` aus, nicht „fehlt“, und die goldenen Dateien enthalten `null`.
  - Parameter, die „keinen Wert“ erlauben (`viewport`, `scheme`, `device`, `on_output`), als `T | undefined` schreiben, sonst lässt sich `undefined` nicht übergeben.
  - Gebaute Objekte mit `Schema.parse(input)` füllen, nicht von Hand.
- Veränderbare Defaults: `.default(() => [])` und `.default(() => ({ notes: "", turns: [] }))` für `Session.conversation` verwenden, damit Instanzen nichts teilen. Das ist die Python-Gleichwertigkeit zu Pydantics Kopie des Defaults.
- Typen aus `z.infer` sind veränderbar (kein `readonly`). Der Code mutiert (`session.status = ...`, `session.messages.push`), also nicht `Readonly` machen.
- Rekursion und Datum gibt es nicht. Die Verschachtelung ist azyklisch (`Event`→`Message`→`ToolResult`→`ImagePart`, `Session`→`Plan`→`TaskSpec`→`Question`). `ToolResult.images` verweist in Python auf `"ImagePart"` vor; in TS einfach `ImagePart` vor `ToolResult` definieren.
- `ToolCall.arguments`: Schlüssel `__proto__` aus JSON nur mit `JSON.parse` lesen, nicht über Objektliterale.
- Pydantic ist im JSON-Modus „lax“ (z. B. `"3"` für einen int, `3.0` für `int`). zod ist streng. Daran hängt kein Test.
- `z.toJSONSchema` (zod v4) ist mit `contracts/schemas` **nicht Byte-gleich**, nur nach einer Normalisierung vergleichbar. Aufruf mit `io: "input"` (Pydantic-Validierungsmodus; im Ausgabemodus würden Felder mit Default zu `required`). Erwartete Unterschiede, im Test zu normalisieren (alles nach Wissen über zod v4, mit der installierten Version prüfen):
  - `title` fehlt in zod (kommt nur über `.meta({title})`), in Pydantic steht es überall. Beim Vergleich `title` ignorieren. Ebenso `description` (Docstrings) und `$schema` (zod setzt es, der Vertrag nicht).
  - `$defs`/`$ref`: Pydantic legt jedes Modell unter `$defs/<Klasse>` ab. zod referenziert nur mit `.meta({id})` oder `reused: "ref"`, sonst inline. Vor dem Vergleich beide Seiten durch Auflösen aller `$ref` normalisieren.
  - `additionalProperties`: Der Vertrag setzt es bei Modellen nicht (Standard „offen“); zod schreibt im Ausgabemodus `false`. Bei `dict[str, Any]` hat der Vertrag `additionalProperties: true`, zod `z.record(z.string(), z.unknown())` dagegen `propertyNames` plus `additionalProperties: {}`. `true` und `{}` gleich behandeln, `propertyNames` ignorieren.
  - `anyOf` vs `oneOf`: `AnyEvent` ist im Vertrag `oneOf` + `discriminator.mapping`; zod gibt für `discriminatedUnion` `oneOf` (oder `anyOf`) ohne `discriminator`. Mengen der Alternativen vergleichen, nicht die Schlüssel. `T | None` ist beidseitig `anyOf: [T, {type:"null"}]`. `Message.parts` ist `anyOf` aus TextPart/ImagePart.
  - `default`: Der Vertrag hat `default` auch beim Diskriminator (`const` + `default`) und bei `default_factory`-Feldern keinen. Defaults nur dort vergleichen, wo die Python-Seite einen hat (und nicht bei `kind`/`type`). Die Defaultwerte selbst auch, `0.0 == 0`.
  - Ganzzahlen: zod fügt `minimum`/`maximum` (±2^53−1) hinzu, Pydantic nicht. Beim Vergleich ignorieren.
  - Literal: Pydantic `const` (+ `type: "string"`), Enums `enum`; zod ähnlich.
  - `required` ist der wichtigste Prüfpunkt: Pflichtmenge je Modell inklusive `kind`/`type`.
  - Vergleich am besten je Modell: Menge der Eigenschaften, `required`, `enum`/`const`-Werte, Typ je Eigenschaft nach Normalisierung. Die Python-Dateien bleiben maßgebend.
  - Reihenfolge der Schlüssel ist egal (die Dateien sind sortiert).

## 5. Vorschlag: Dateien in `ts/packages/core/src/models/` (je ≤ 500 Zeilen)
- `messages.ts` (~150 Z.): TextPart, ImagePart, ToolCall, ToolResult, Message, Usage, ToolSpec, Capabilities, ChatRequest, StreamItem, `messageText`, `addUsage`, `textMessage`, `Role`.
- `plan.ts` (~100 Z.): Question, TaskSpec, StepStatus, Step, Plan, Todo.
- `plan-graph.ts` (~120 Z.): `nextReadyStep`, `readySteps`, `validateGraph`, `findStep`, `checklist`, `MARKS`.
- `events.ts` (~220 Z.): Basisform `eventBase`, 16 Ereignisse, GuidelineFinding, ReleaseFinding, `EVENT_SCHEMAS` (16), `AnyEvent`, `parseEvent`, `Event`-Typ, Re-Export von `Todo`.
- `ports.ts` (~150 Z.): Turn, Conversation, Session, Command, CommandResult, SandboxPolicy, Answer, Approval, PageView, AppleIssue, AppleBuildResult, AppleScreen, `NOTES_CHARS`.
- `errors.ts` (~50 Z.): `SessionNotFoundError`, `JobNotFoundError`, `BrowserError`, `AppleBuildError`.
- `port-interfaces.ts` (~120 Z., nur Typen, wenn die Karte „Port-Typen“ die Protocols einschließt, sonst später): `Store`, `BoardStore`, `EventBus`, `Executor`, `Renderer`, `Browser`, `BrowserFactory`, `AppleBuilder`.
  - `EventBus.subscribe` liefert ein asynchrones Iterator-Objekt mit `return()`/`aclose`-Äquivalent (Tests schließen Abonnements).
  - `BoardStore` wird zur Laufzeit per `isinstance` geprüft (`board.py`). In TS ein Typwächter statt `instanceof`, das gehört zur Board-Karte.
- `index.ts`: Re-Exporte; `ts/packages/core/src/index.ts` exportiert dann `./models/index.js` (Pfade mit `.js`-Endung, `nodenext`).
- Ein zirkulärer Import entsteht nicht: `messages`/`plan` → `events` → `ports`.

**Tests** in `ts/packages/core/test/models/` (das Muster `vitest run models` trifft das Verzeichnis):
- `messages.test.ts`, `events.test.ts`, `plan.test.ts`, `plan-graph.test.ts`, `ports.test.ts`, `errors.test.ts`.
- `contracts.test.ts`: liest `contracts/schemas/{events,messages,plan,ports}/*.json` über `import.meta.url` (fünf Ebenen aufwärts bis zur Repo-Wurzel) mit einem Normalisierer wie oben. Er prüft außerdem, dass jedes Schema einen Gegenpart in zod hat und umgekehrt.
- `golden-events.test.ts`: die goldenen Ereignisse (Runs und Evals) parsen und zurückgeben.

## Offene Fragen an den Orchestrator
1. `type`/`kind` beim Lesen streng (Vertrag) oder tolerant (Python)?
2. Plan-Funktionen in U10 (Empfehlung ja, siehe oben).
3. Gehören die Port-Protocols zu U10?
4. Wer fügt `zod` zu `package.json` und `package-lock.json` hinzu?

## Entscheidungen des Orchestrators (verbindlich für U10)
1. `type`/`kind` beim Lesen **streng** wie der Vertrag: `z.discriminatedUnion` für `AnyEvent` und für `Message.parts`; Literal ohne `.default`. Bauhelfer (`textPart(text)`, `imagePart(...)`, Ereignis-Bauer bzw. `z.input`-basierte Fabriken) ergänzen den Diskriminator beim Bauen. Abweichung zu Python (ungetaggte Union) wird in PROGRESS.md als Entscheidung notiert.
2. Plan-Funktionen gehören in U10: `models/plan-graph.ts` mit `nextReadyStep`, `readySteps`, `validateGraph`, `findStep`, `checklist`, `MARKS`; Fehlertexte zeichengleich; ganze `tests/test_plan.py` portieren.
3. Port-Protocols gehören in U10, aber **nur als Typen** (`models/port-interfaces.ts`: Store, BoardStore, EventBus, Executor, Renderer, Browser, BrowserFactory, AppleBuilder), ohne Implementierung; ein Typtest (`expectTypeOf` oder Kompiliertest) reicht. Fehlerklassen in `models/errors.ts`.
4. `zod` ^4.6.7 ist bereits vom Orchestrator in `ts/packages/core/package.json` und `ts/package-lock.json` eingetragen (Worktree /home/user/u10, noch nicht committet). Keine weiteren Pakete, kein Ajv.
5. Methoden werden freie Funktionen (`messageText`, `addUsage`, `textMessage`, …). Schlüsselreihenfolge der zod-Formen = Python-Feldreihenfolge.
6. Vertragsprüfung: `z.toJSONSchema(schema, { io: "input" })` gegen `contracts/schemas/{events,messages,plan,ports}/*.json` mit dem Normalisierer aus Abschnitt 4 (title/description/$schema ignorieren, $ref auflösen, Ganzzahl-min/max ignorieren, `required`-Mengen, Eigenschaftsmengen, enum/const, Defaults wo Python einen hat). Jede Schemadatei braucht einen zod-Gegenpart und umgekehrt.
7. Goldene Ereignisse aus `contracts/golden/{runs,evals}/*.json` parsen und als geparstes JSON vergleichen (nicht als String).
