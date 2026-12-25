# API of the store listing (card U41c), as the tests use it

Extends `API.md` (U39). Python is `src/forge/apple_listing.py` and the constants and `save_screen` of
`apple_flow.py` and `app_flow.py`. Scope and names are from `docs/umbau/u41bc-port-note.md` (B6 and the decisions
at its end). Tests: `store-listing.test.ts`, `store-listing-problems.test.ts`, `store-listing-contract.test.ts`
here, and `packages/local/test/store-listing-files.test.ts`.

```ts
// packages/core/src/factory/store-listing.ts (pure: no node: module), re-exported by factory/index.ts
export const LISTING: string; //      ".forge/out/apple/listing.json" ("/" on every platform)
export const SCREENS_DIR: string; //  ".forge/out/apple"
export const OUT_DIR: string; //      ".forge/out/app"

export const APPROVE: string; //      "Ready for Apple"
export const GO_LIVE: string; //      "Ready to go live"
export const SEND_BACK: string; //    "Send it back to the agent"
export const NOT_YET: string; //      "Not yet"
export const APPLE_OPTIONS: readonly string[]; //    [NOT_YET, APPROVE, SEND_BACK], in this order
export const GO_LIVE_OPTIONS: readonly string[]; //  [NOT_YET, GO_LIVE, SEND_BACK], in this order

export const FREQUENCIES: readonly string[]; //        NONE, INFREQUENT, FREQUENT
export const CATEGORIES: readonly string[]; //         the 24, in Python's order
export const AGE_RATING_FIELDS: readonly string[]; //  the 18 names, in Python's order
export const LIMITS: {
  name: 30; subtitle: 30; description: 4000; keywords: 100; promotional_text: 170; whats_new: 4000;
}; //  exactly these six, as Forge Web's client has them (keywords count bytes)

// zod objects, each with a type of the same name; unknown keys dropped; keys in Python's order
export const AgeRating, PrivacyAnswer, ListingDraft, StoreListing;

export interface ListingProblem {
  loc: (string | number)[]; // pydantic's loc: ["privacy", 0, "data_type"]; [] for the whole input
  msg: string; //              pydantic's msg, character for character
}
export function listingProblems(error: z.ZodError): ListingProblem[];
export function problemsText(problems: readonly ListingProblem[]): string;
//   Forge Web's problems_of: `${loc.join(".") || "listing"}: ${msg}` joined by "; ", at most 2000 characters

export function screenFileName(platform: ApplePlatform, dark: boolean): string; // "ios-dark.png"
//   throws for anything that is not one of the four platforms (foreign input that goes into a path)

// packages/local/src/apple/store-files.ts, exported from packages/local/src/index.ts
export function saveListing(root: string, listing: StoreListing): Promise<void>;
//   join(root, LISTING) = JSON.stringify(listing, null, 2) as UTF-8, no newline at the end, through writeBelow
export function saveScreen(root: string, screen: AppleScreen): Promise<void>;
//   join(root, SCREENS_DIR, screenFileName(...)) = the decoded image, through writeBelow; rejects for a platform
//   that is not one of the four, before any folder is made
```

- **Why the two writers are in `@forge/local`:** they must not follow links, `writeBelow` does that and lives there,
  and core may not import `@forge/local` (rule 5, `architecture.test.ts`). `saveReport` (U40b) is the precedent.
- **`listingProblems` gets only the error**, of `StoreListing.safeParse(data)` or `ListingDraft.safeParse(data)`
  called without options. Some texts need the refused value ("not 41", "unable to interpret input", "Field
  required"), which zod leaves out of its issues; an `error` function in the schema does see it (`issue.input`).
- **Too long lists:** only the length is reported, not the bad entries, as pydantic does (zod 4.6.7 already does so).
- **Lax booleans** in all eight boolean fields (`laxBool` of `manifest-lax.ts`), nothing else is converted. The
  caller's data is not changed.
- **Defaults:** the contract test reads them from parsed values, because zod leaves the default of a preprocessed
  field out of its input schema.
- **URLs:** white space is Unicode's `White_Space` (`[^\p{White_Space}]` with the `u` flag), while the message shows
  Python's pattern. The pattern must appear in zod's JSON Schema; its text is not compared.
- **Texts** are measured in code points, `keywords` in UTF-8 bytes. Lone surrogates are left open.
- **Left open:** a screenshot's malformed base64 (Python drops foreign characters but refuses wrong padding, Node
  accepts both) and any size limit; the class of the error `screenFileName` throws; pydantic's error `type`.
- **Not in this card:** `saveApproval`, the texts of stage B, the release's `desktop.png`/`phone.png` writer.
