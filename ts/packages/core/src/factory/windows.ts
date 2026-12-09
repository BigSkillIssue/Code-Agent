// The Windows app of a full-stack product (Python: windows_template.py and app_template.windows_app): WinUI 3 on
// .NET 10 from `templates/windows/`, rendered like the full-stack template, with the icon drawn in png-ico.ts.
// People download it from the product's website, so it sells there too, never in a store.
import { encoded, render, TEMPLATE_ROOT, templateFiles } from "./engine.js";
import { namespaceOf } from "./names.js";
import { icon } from "./png-ico.js";

/** The kind of the Windows app's templates. */
export const WINDOWS_KIND = "windows";
/** The app's icon, below the Windows app. */
export const ICON = "App/App.ico";

/** The product's Windows app, in `windows/`: a client of its server's API, downloaded from its website. */
export async function windowsApp(
  name: string,
  title: string,
  features: Iterable<string>,
  appsDomain: string,
  templateRoot: string = TEMPLATE_ROOT,
): Promise<Map<string, Uint8Array>> {
  const values = {
    name,
    title,
    namespace: namespaceOf(title),
    staging: `https://${name}.staging.${appsDomain}`,
    production: `https://${name}.${appsDomain}`,
  };
  const own = [...features].filter((feature) => feature === "payments"); // sold on the website, not in a store
  const made = new Map<string, Uint8Array>();
  for (const [path, text] of await templateFiles({ kind: WINDOWS_KIND, features: own, templateRoot })) {
    made.set(path, encoded(path, render(text, values, own)));
  }
  made.set(ICON, icon());
  return new Map([...made].map(([path, data]) => [`windows/${path}`, data]));
}
