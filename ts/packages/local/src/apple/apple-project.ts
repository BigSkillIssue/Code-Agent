// Recognizing an Apple project and what xcodebuild shall open in it (Python: runtime/apple.py::is_apple_project and
// XcodeBuilder.project in xcode_builder.py). Nothing runs here.
import { readdir, stat } from "node:fs/promises";
import { join } from "node:path";
import { AppleBuildError, checkedProject, compareCodePoints } from "@forge/core";

/** XcodeGen's description of a project. */
export const PROJECT_SPEC = "project.yml";

/** True for an existing file (or a link to one). */
export async function isFile(path: string): Promise<boolean> {
  return stat(path).then(
    (info) => info.isFile(),
    () => false,
  );
}

/** The names in a folder with this ending, ordered as Python's `sorted()`; none when it cannot be read. */
export async function namesWithEnding(folder: string, ending: string): Promise<string[]> {
  // As Python's glob: a missing or unreadable folder is an empty one.
  const names = await readdir(folder).catch((): string[] => []);
  return names.filter((name) => name.endsWith(ending)).sort(compareCodePoints);
}

/** True for a folder with an XcodeGen spec or an Xcode project or workspace at its top. */
export async function isAppleProject(root: string): Promise<boolean> {
  return (
    (await isFile(join(root, PROJECT_SPEC))) ||
    (await namesWithEnding(root, ".xcodeproj")).length > 0 ||
    (await namesWithEnding(root, ".xcworkspace")).length > 0
  );
}

/** xcodebuild's `-workspace` or `-project` arguments for the folder, none for a Swift package. */
export async function findProject(root: string): Promise<string[]> {
  const [workspace] = await namesWithEnding(root, ".xcworkspace");
  if (workspace !== undefined) {
    return ["-workspace", checkedProject(workspace)];
  }
  const [project] = await namesWithEnding(root, ".xcodeproj");
  if (project !== undefined) {
    return ["-project", checkedProject(project)];
  }
  if (await isFile(join(root, "Package.swift"))) {
    return [];
  }
  throw new AppleBuildError("no Xcode project here", "add a project.yml (XcodeGen) or an .xcodeproj");
}
