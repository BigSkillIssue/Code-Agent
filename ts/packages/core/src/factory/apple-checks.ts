// Checks of names that come from the project or from Apple's tools before they go into a path or an argument list
// (new in TypeScript: decision 8 of docs/umbau/u41bc-port-note.md). The project is somebody else's code: a name
// may not leave its folder, and none may be read as an option. Each check returns the name it was given.
import { AppleBuildError } from "../models/errors.js";
import { pyRepr } from "./names.js";

// Without the "m" flag JavaScript's `$` matches only at the very end, not before a last line break as Python's.
const BUNDLE_ID = /^[A-Za-z0-9][A-Za-z0-9.-]*$/;
const UDID = /^[A-Za-z0-9][A-Za-z0-9-]*$/;

/** The scheme, unless xcodebuild would read it as an option. */
export function checkedScheme(scheme: string): string {
  return noOption("scheme", scheme);
}

/** The file name of the project or workspace, unless xcodebuild would read it as an option. */
export function checkedProject(name: string): string {
  return noOption("project", name);
}

/** The name of a `what`, unless it starts like an option. */
function noOption(what: string, name: string): string {
  if (name.startsWith("-")) {
    throw new AppleBuildError(`a ${what} may not start with a dash: ${pyRepr(name)}`);
  }
  return name;
}

/** The bundle ID, if it is one. */
export function checkedBundleId(id: string): string {
  if (!BUNDLE_ID.test(id)) {
    throw new AppleBuildError(`the app's CFBundleIdentifier is no bundle ID: ${pyRepr(id)}`);
  }
  return id;
}

/** The name of the app's program, if it stays in the app's own folder. */
export function checkedExecutable(name: string): string {
  if (["", ".", ".."].includes(name) || name.includes("/") || name.startsWith("-")) {
    throw new AppleBuildError(`the app's CFBundleExecutable is no file name: ${pyRepr(name)}`);
  }
  return name;
}

/** The simulator's UDID, if it is safe in a file name and as an argument. */
export function checkedUdid(udid: string): string {
  if (!UDID.test(udid)) {
    throw new AppleBuildError(`simctl listed a simulator with a strange UDID: ${pyRepr(udid)}`);
  }
  return udid;
}
