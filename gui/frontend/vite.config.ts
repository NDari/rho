import { fileURLToPath } from "node:url";
import { defineConfig } from "vite";
import { svelte } from "@sveltejs/vite-plugin-svelte";
import wails from "@wailsio/runtime/plugins/vite";
import license from "rollup-plugin-license";

// The licence types the frontend's bundled packages may have. A build
// that bundles a package with another licence, or with none, fails.
const allowed = "(MIT OR ISC OR BSD-2-Clause OR BSD-3-Clause OR Apache-2.0 OR 0BSD)";

export default defineConfig({
  server: {
    host: "127.0.0.1",
    port: Number(process.env.WAILS_VITE_PORT) || 9245,
    strictPort: true,
  },
  plugins: [
    svelte(),
    wails("./bindings"),
    {
      // Lists the licences of the packages in the bundle, for
      // THIRD_PARTY_LICENSES.txt (see scripts/licenses.sh).
      ...license({
        thirdParty: {
          allow: { test: allowed, failOnUnlicensed: true, failOnViolation: true },
          output: {
            file: fileURLToPath(new URL("./dist/third-party-licenses.txt", import.meta.url)),
            template: (deps) =>
              [...deps]
                .sort((a, b) => (a.name ?? "").localeCompare(b.name ?? ""))
                .map((d) => {
                  // @wailsio/runtime ships no licence file; it is part of Wails (MIT).
                  const text = d.licenseText ?? `${d.license} licence; the package ships no licence text.`;
                  const notice = d.noticeText ? `\n${d.noticeText.trim()}\n` : "";
                  return `== ${d.name} ${d.version} (${d.license})\n\n${text.trim()}\n${notice}`;
                })
                .join("\n"),
          },
        },
      }),
      apply: "build",
    },
  ],
});
