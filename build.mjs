// Bundles the extension into dist/. MV3 forbids remote code, so Firebase must be bundled.
import { build, context } from "esbuild";
import { cpSync, mkdirSync, rmSync } from "node:fs";

const watch = process.argv.includes("--watch");

rmSync("dist", { recursive: true, force: true });
mkdirSync("dist/popup", { recursive: true });

const copyStatic = () => {
  cpSync("manifest.json", "dist/manifest.json");
  cpSync("static", "dist", { recursive: true });
};

const options = {
  entryPoints: {
    background: "src/background.js",
    "popup/popup": "src/popup/popup.js",
    offscreen: "src/offscreen.js",
  },
  bundle: true,
  format: "esm",
  target: "chrome120",
  outdir: "dist",
  sourcemap: true,
  logLevel: "info",
};

copyStatic();
if (watch) {
  const ctx = await context(options);
  await ctx.watch();
  console.log("Watching... (re-run build if you change manifest.json or static/)");
} else {
  await build(options);
}
