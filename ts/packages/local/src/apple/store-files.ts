// The files of the App Store listing (Python: apple_listing.save_listing and apple_flow.save_screen). They go into
// the project, where a sandboxed command can plant links, so they are written only through writeBelow.
import { join } from "node:path";
import { type AppleScreen, LISTING, SCREENS_DIR, type StoreListing, screenFileName } from "@forge/core";
import { writeBelow } from "../runtime/nofollow.js";

/** Writes the listing where the user and a server find it. */
export async function saveListing(root: string, listing: StoreListing): Promise<void> {
  await writeBelow(root, join(root, ...LISTING.split("/")), JSON.stringify(listing, null, 2));
}

/** Saves a screenshot under `.forge/out/apple/` for the user to look at; rejects for an unknown platform. */
export async function saveScreen(root: string, screen: AppleScreen): Promise<void> {
  const name = screenFileName(screen.platform, screen.dark);
  const data = Buffer.from(screen.image.data_b64, "base64");
  await writeBelow(root, join(root, ...SCREENS_DIR.split("/"), name), data);
}
