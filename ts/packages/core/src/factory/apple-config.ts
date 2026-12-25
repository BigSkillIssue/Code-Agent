// The settings of Apple builds (Python: AppleConfig in config.py), part of the whole Forge configuration.
import { z } from "zod";

/** The simulator each platform runs on; the newest one of the same family when it is not installed. */
export const DEFAULT_DEVICES: Readonly<Record<"ios" | "ipados" | "watchos", string>> = {
  ios: "iPhone 16",
  ipados: "iPad Pro 13-inch (M4)",
  watchos: "Apple Watch Series 10 (46mm)",
};

/** Building Apple apps: Xcode on this Mac, or the remote Mac a server provides. */
export const AppleConfig = z.strictObject({
  timeout_s: z.number().default(1800), // one build, test run or archive
  max_screenshots: z.int().default(40), // per session
  // Review the request, the plan and the built app against Apple's guidelines, and ask the user to approve it.
  review: z.boolean().default(false),
  // After the user approves the app, draft its App Store listing and have it reviewed.
  listing: z.boolean().default(true),
  devices: z.record(z.string(), z.string()).default(() => ({ ...DEFAULT_DEVICES })),
});
/** Building Apple apps: Xcode on this Mac, or the remote Mac a server provides. */
export type AppleConfig = z.infer<typeof AppleConfig>;
