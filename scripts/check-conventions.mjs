import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync } from "node:fs";

const failures = [];
const fail = (message) => failures.push(message);

for (const file of [
  "CLAUDE.md",
  "GEMINI.md",
  ".cursorrules",
  ".windsurfrules",
  ".clinerules",
  "CONTEXT.md",
  ".mise.toml",
]) {
  if (existsSync(file)) {
    fail(`forbidden legacy root file: ${file} — delete it.`);
  }
}

for (const dir of ["docs/superpowers", "docs/plans", ".grok"]) {
  if (existsSync(dir)) {
    fail(`forbidden leftover plan/workflow directory: ${dir} — delete it.`);
  }
}

const tauriConfig = JSON.parse(
  readFileSync("src-tauri/tauri.conf.json", "utf8"),
);
const resources = tauriConfig?.bundle?.resources ?? {};
if (JSON.stringify(resources).includes("models/")) {
  fail(
    'src-tauri/tauri.conf.json bundle.resources references "models/" — bundled models are not allowed; remove the entry.',
  );
}
const trackedModels = execFileSync("git", ["ls-files", "src-tauri/models"], {
  encoding: "utf8",
})
  .split("\n")
  .filter(Boolean);
for (const file of trackedModels) {
  if (file.endsWith(".onnx")) {
    fail(`${file}: .onnx models must not be committed to the repo.`);
  }
}

const generatedDir = "docs/references/generated";
const scriptsReadme = readFileSync("scripts/README.md", "utf8");
for (const file of readdirSync(generatedDir)) {
  if (!file.endsWith(".md")) continue;
  const path = `${generatedDir}/${file}`;
  if (!scriptsReadme.includes(path)) {
    fail(
      `${path} is not referenced in scripts/README.md — add it to the script's output docs.`,
    );
  }
}

const rawDeref = /unsafe\s*\{\s*&\*/;
for (const file of readdirSync("src-tauri/src", { recursive: true })) {
  const path = `src-tauri/src/${file}`;
  if (!path.endsWith(".rs")) continue;
  if (rawDeref.test(readFileSync(path, "utf8"))) {
    fail(
      `${path}: Use std::ptr::NonNull::new(p) + .as_ref() instead of raw &*p (CodeQL).`,
    );
  }
}

const errorKeys = new Set(
  [
    ...readFileSync("src/lib/errors.ts", "utf8").matchAll(
      /i18next\.t\(\s*"errors\.([A-Za-z0-9_]+)"\s*\)/g,
    ),
  ].map((match) => match[1]),
);
const enLocale = JSON.parse(readFileSync("src/locales/en.json", "utf8"));
for (const key of errorKeys) {
  const value = enLocale?.errors?.[key];
  if (typeof value !== "string" || value.length === 0) {
    fail(
      `src/locales/en.json is missing errors.${key} used in src/lib/errors.ts — add a non-empty string.`,
    );
  }
}

const avoidedTerms = /\b(cloud folder|remote librar(?:y|ies)|local mirror)\b/i;
function scanLocaleStrings(node, path) {
  if (typeof node === "string") {
    const match = node.match(avoidedTerms);
    if (match) {
      fail(
        `src/locales/en.json:${path} uses "${match[0]}" — use the canonical terms "Remote Repository" and "Local Working Copy" instead.`,
      );
    }
    return;
  }
  if (node && typeof node === "object") {
    for (const [key, value] of Object.entries(node)) {
      scanLocaleStrings(value, path ? `${path}.${key}` : key);
    }
  }
}
scanLocaleStrings(enLocale, "");

if (failures.length > 0) {
  for (const message of failures) console.error(message);
  process.exit(1);
}
