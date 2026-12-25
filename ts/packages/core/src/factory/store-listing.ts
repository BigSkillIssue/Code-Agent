// The App Store listing (Python: apple_listing.py, and the constants of apple_flow.py and app_flow.py): what the
// App Store shows about an Apple app, within Apple's limits, and the names around its approval. The support,
// marketing and privacy policy URLs are always left for the user, never invented: a draft does not know them.
// Keys are in Python's field order; list and object defaults are factories so that no two parses share one.
import { z } from "zod";
import { ApplePlatform } from "../models/index.js";
import { laxBool } from "./manifest-lax.js";
import { modelText, patternText } from "./pydantic-text.js";
import { pydanticText } from "./store-listing-problems.js";

export { type ListingProblem, listingProblems, problemsText } from "./store-listing-problems.js";

// Paths in the project, with "/" on every platform: they are shown, sent and compared as texts.
/** The folder of the Apple app's screenshots and store listing. */
export const SCREENS_DIR = ".forge/out/apple";
/** The store listing, for the user (or a server) to finish and send to Apple. */
export const LISTING = `${SCREENS_DIR}/listing.json`;
/** The folder of a product's check report and screenshots. */
export const OUT_DIR = ".forge/out/app";

/** The answer that approves an app for Apple. */
export const APPROVE = "Ready for Apple";
/** The answer that lets a product go live. */
export const GO_LIVE = "Ready to go live";
/** The answer that asks the agent for changes. */
export const SEND_BACK = "Send it back to the agent";
/** The answer that decides nothing, and the default. */
export const NOT_YET = "Not yet";
// Forge Web recognises the two questions by exactly these options in this order.
/** The answers to "Is the app ready for Apple?". */
export const APPLE_OPTIONS: readonly string[] = [NOT_YET, APPROVE, SEND_BACK];
/** The answers to "May the product go live?". */
export const GO_LIVE_OPTIONS: readonly string[] = [NOT_YET, GO_LIVE, SEND_BACK];

/** Apple's limits a client shows next to the fields: characters, but bytes for the keywords. */
export const LIMITS = {
  name: 30,
  subtitle: 30,
  description: 4000,
  keywords: 100,
  promotional_text: 170,
  whats_new: 4000,
} as const;

// The patterns as Python writes them, for the messages.
const LOCALE_PATTERN = "^[a-z]{2,3}(-[A-Za-z]{2,4})?$";
const URL_PATTERN = String.raw`^$|^https://\S{1,1990}$`;
// pydantic's \S follows Unicode's White_Space. JavaScript's does not: it would let U+0085, a line break, through.
const URL_REGEX = /^$|^https:\/\/[^\p{White_Space}]{1,1990}$/u;

const text = z.string({ error: pydanticText });
const url = text.regex(URL_REGEX, patternText(URL_PATTERN)).default("");
const frequency = z.enum(["NONE", "INFREQUENT", "FREQUENT"], { error: pydanticText });
const often = frequency.default("NONE");
const category = z.enum(
  [
    "BOOKS",
    "BUSINESS",
    "DEVELOPER_TOOLS",
    "EDUCATION",
    "ENTERTAINMENT",
    "FINANCE",
    "FOOD_AND_DRINK",
    "GAMES",
    "GRAPHICS_AND_DESIGN",
    "HEALTH_AND_FITNESS",
    "LIFESTYLE",
    "MEDICAL",
    "MUSIC",
    "NAVIGATION",
    "NEWS",
    "PHOTO_AND_VIDEO",
    "PRODUCTIVITY",
    "REFERENCE",
    "SHOPPING",
    "SOCIAL_NETWORKING",
    "SPORTS",
    "TRAVEL",
    "UTILITIES",
    "WEATHER",
  ],
  { error: pydanticText },
);
// Converted as pydantic does ("yes", 1); a value it refuses is passed on for zod to refuse.
const flag = z
  .preprocess((value) => laxBool(value) ?? value, z.boolean({ error: pydanticText }))
  .default(false);

/** How often something occurs in the app, as the age rating asks it. */
export const FREQUENCIES: readonly string[] = frequency.options;
/** The App Store's categories. */
export const CATEGORIES: readonly string[] = category.options;

/** Answers to App Store Connect's age rating questions. */
export const AgeRating = z.object(
  {
    alcohol_tobacco_or_drug_use_or_references: often,
    contests: often,
    gambling_simulated: often,
    guns_or_other_weapons: often,
    horror_or_fear_themes: often,
    mature_or_suggestive_themes: often,
    medical_or_treatment_information: often,
    profanity_or_crude_humor: often,
    sexual_content_graphic_and_nudity: often,
    sexual_content_or_nudity: often,
    violence_cartoon_or_fantasy: often,
    violence_realistic: often,
    violence_realistic_prolonged_graphic_or_sadistic: often,
    gambling: flag,
    unrestricted_web_access: flag,
    user_generated_content: flag,
    messaging_and_chat: flag,
    advertising: flag,
  },
  { error: modelText("AgeRating") },
);
/** Answers to App Store Connect's age rating questions. */
export type AgeRating = z.infer<typeof AgeRating>;

/** The names of the age rating questions, in the model's order. */
export const AGE_RATING_FIELDS: readonly string[] = Object.keys(AgeRating.shape);

/** One kind of data the app collects, as App Store Connect's privacy questions ask it. */
export const PrivacyAnswer = z.object(
  {
    data_type: text.min(1).max(100), // e.g. "Crash Data", "Email Address"
    purposes: z
      .array(text, { error: pydanticText })
      .max(10)
      .default(() => []),
    linked_to_user: flag,
    used_for_tracking: flag,
  },
  { error: modelText("PrivacyAnswer") },
);
/** One kind of data the app collects, as App Store Connect's privacy questions ask it. */
export type PrivacyAnswer = z.infer<typeof PrivacyAnswer>;

/** What the writer drafts: everything but the URLs, within Apple's limits. */
export const ListingDraft = z.object(
  {
    locale: text.regex(new RegExp(LOCALE_PATTERN), patternText(LOCALE_PATTERN)).default("en-US"),
    name: text.min(2).max(LIMITS.name),
    subtitle: text.max(LIMITS.subtitle).default(""),
    description: text.min(1).max(LIMITS.description),
    keywords: text // comma-separated
      .refine(keywordsFit, `Value error, the keywords may take at most ${LIMITS.keywords} bytes`)
      .default(""),
    promotional_text: text.max(LIMITS.promotional_text).default(""),
    whats_new: text.max(LIMITS.whats_new).default(""), // only for versions after the first
    copyright: text.max(200).default(""),
    primary_category: category,
    secondary_category: category.nullable().default(null),
    age_rating: AgeRating.default(() => AgeRating.parse({})),
    collects_data: flag,
    privacy: z
      .array(PrivacyAnswer, { error: pydanticText })
      .max(40)
      .default(() => []),
    notes: z // for the user to check
      .array(text, { error: pydanticText })
      .max(20)
      .default(() => []),
  },
  { error: modelText("ListingDraft") },
);
/** What the writer drafts: everything but the URLs, within Apple's limits. */
export type ListingDraft = z.infer<typeof ListingDraft>;

/** The listing as the App Store shows it; the user adds the URLs. */
export const StoreListing = z.object(
  // Not ListingDraft.extend(): that would keep the draft's name in the message for a wrong input.
  { ...ListingDraft.shape, support_url: url, marketing_url: url, privacy_policy_url: url },
  { error: modelText("StoreListing") },
);
/** The listing as the App Store shows it; the user adds the URLs. */
export type StoreListing = z.infer<typeof StoreListing>;

/** The file name of a screenshot in SCREENS_DIR; throws for an unknown platform. */
export function screenFileName(platform: ApplePlatform, dark: boolean): string {
  // Checked although it is typed: a Mac worker's answer is foreign input, and this goes into a path.
  return `${ApplePlatform.parse(platform)}-${dark ? "dark" : "light"}.png`;
}

/** True when the keywords fit: Apple counts their bytes, not their letters. */
function keywordsFit(keywords: string): boolean {
  return new TextEncoder().encode(keywords).length <= LIMITS.keywords;
}
