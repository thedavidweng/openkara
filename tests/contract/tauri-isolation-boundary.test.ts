import { existsSync, readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, test } from "vite-plus/test";

const repoRoot = fileURLToPath(new URL("../..", import.meta.url));
const srcRoot = path.join(repoRoot, "src");
const websiteSrcRoot = path.join(repoRoot, "website", "src");
const rustRoot = path.join(repoRoot, "src-tauri", "src");

function repoPath(file: string): string {
  return path.relative(repoRoot, file).split(path.sep).join("/");
}

function walkFiles(root: string, extensions: Set<string>): string[] {
  const files: string[] = [];
  for (const entry of readdirSync(root, { withFileTypes: true })) {
    const fullPath = path.join(root, entry.name);
    if (entry.isDirectory()) {
      files.push(...walkFiles(fullPath, extensions));
    } else if (extensions.has(path.extname(entry.name))) {
      files.push(fullPath);
    }
  }
  return files.sort();
}

function isTypeScriptTestFile(file: string): boolean {
  return /\.(test|spec)\.tsx?$/.test(file);
}

function isRustTestFile(file: string): boolean {
  const normalized = file.split(path.sep).join("/");
  return (
    /(?:^|\/)tests\//.test(normalized) ||
    /(?:^|\/)(?:tests|[^/]+_tests)\.rs$/.test(normalized)
  );
}

function stripComments(source: string): string {
  let stripped = "";
  let mode: "code" | "line-comment" | "block-comment" | "string" = "code";
  let quote = "";
  let index = 0;

  while (index < source.length) {
    const char = source[index];
    const next = source[index + 1];

    if (mode === "line-comment") {
      if (char === "\n") {
        stripped += char;
        mode = "code";
      }
      index++;
      continue;
    }

    if (mode === "block-comment") {
      if (char === "*" && next === "/") {
        stripped += "  ";
        index += 2;
        mode = "code";
      } else {
        stripped += char === "\n" ? char : " ";
        index++;
      }
      continue;
    }

    if (mode === "string") {
      stripped += char;
      if (char === "\\" && next !== undefined) {
        stripped += next;
        index += 2;
        continue;
      }
      if (char === quote) {
        mode = "code";
      }
      index++;
      continue;
    }

    if (char === "/" && next === "/") {
      mode = "line-comment";
      index += 2;
      continue;
    }
    if (char === "/" && next === "*") {
      mode = "block-comment";
      index += 2;
      continue;
    }
    if (char === "'" || char === '"' || char === "`") {
      mode = "string";
      quote = char;
    }
    stripped += char;
    index++;
  }

  return stripped;
}

const FROM_IMPORT_PATTERN =
  /(?:^|[;\r\n])\s*(?:import|export)\s+(?:type\s+)?[^;]*?\sfrom\s*["']([^"']+)["']/g;
const SIDE_EFFECT_IMPORT_PATTERN = /(?:^|[;\r\n])\s*import\s*["']([^"']+)["']/g;
const DYNAMIC_IMPORT_PATTERN = /\bimport\s*\(\s*["']([^"']+)["']\s*\)/g;

function specifiersIn(sourceWithoutComments: string): string[] {
  return [
    ...sourceWithoutComments.matchAll(FROM_IMPORT_PATTERN),
    ...sourceWithoutComments.matchAll(SIDE_EFFECT_IMPORT_PATTERN),
  ]
    .sort((left, right) => left.index - right.index)
    .map((match) => match[1]);
}

function staticImportSpecifiers(source: string): string[] {
  return specifiersIn(stripComments(source));
}

function directImportSpecifiers(source: string): string[] {
  const withoutComments = stripComments(source);
  return [
    ...specifiersIn(withoutComments),
    ...withoutComments.matchAll(DYNAMIC_IMPORT_PATTERN),
  ].map((match) => match[1]);
}

function isTauriSpecifier(specifier: string): boolean {
  return specifier === "@tauri-apps" || specifier.startsWith("@tauri-apps/");
}

const typeScriptExtensions = new Set([".ts", ".tsx"]);

function typeScriptFilesUnder(root: string): string[] {
  return walkFiles(root, typeScriptExtensions).filter(
    (file) => !isTypeScriptTestFile(file),
  );
}

const typeScriptFiles = typeScriptFilesUnder(srcRoot);
const desktopTauriAllowlist = new Set([
  "src/lib/tauri/invoke.ts",
  "src/lib/fullscreen-player.ts",
  "src/lib/native-context-menu.ts",
  "src/lib/notifications.ts",
  "src/playback/youtube-watch-native.ts",
  "src/runtime/window-shell-runtime.ts",
]);

function isDesktopTauriPath(file: string): boolean {
  return (
    file.startsWith("src/platform/tauri/") || desktopTauriAllowlist.has(file)
  );
}

function resolveLocalModule(
  specifier: string,
  fromFile: string,
): string | null {
  let base: string;
  if (specifier.startsWith("@/")) {
    base = path.join(srcRoot, specifier.slice(2));
  } else if (specifier.startsWith(".")) {
    base = path.resolve(path.dirname(fromFile), specifier);
  } else {
    return null;
  }

  const scriptExtensions = new Set([".ts", ".tsx", ".js", ".jsx"]);
  const extension = path.extname(base);
  const hasScriptExtension = scriptExtensions.has(extension);
  if (extension && !hasScriptExtension && existsSync(base)) {
    return null;
  }

  const candidates = hasScriptExtension
    ? [
        base,
        ...(extension === ".js"
          ? [base.replace(/\.js$/, ".ts"), base.replace(/\.js$/, ".tsx")]
          : []),
        ...(extension === ".jsx" ? [base.replace(/\.jsx$/, ".tsx")] : []),
      ]
    : [
        `${base}.ts`,
        `${base}.tsx`,
        `${base}.js`,
        `${base}.jsx`,
        path.join(base, "index.ts"),
        path.join(base, "index.tsx"),
        path.join(base, "index.js"),
        path.join(base, "index.jsx"),
      ];

  const resolved = candidates.find((candidate) => existsSync(candidate));
  if (!resolved) {
    return null;
  }
  const sourceRoots = [srcRoot, websiteSrcRoot];
  return sourceRoots.some(
    (root) => resolved === root || resolved.startsWith(root + path.sep),
  )
    ? resolved
    : null;
}

function findStaticTauriEdges(entryFile: string): string[] {
  const violations: string[] = [];
  const visited = new Set<string>();
  const pending = [entryFile];

  while (pending.length > 0) {
    const file = pending.pop()!;
    if (visited.has(file)) {
      continue;
    }
    visited.add(file);

    for (const specifier of staticImportSpecifiers(
      readFileSync(file, "utf8"),
    )) {
      if (isTauriSpecifier(specifier)) {
        violations.push(`${repoPath(file)} statically imports ${specifier}`);
        continue;
      }
      const resolved = resolveLocalModule(specifier, file);
      if (resolved && !visited.has(resolved)) {
        pending.push(resolved);
      }
    }
  }

  return violations;
}

describe("Tauri isolation boundary", () => {
  test("TypeScript imports @tauri-apps only in the desktop adapter allowlist", () => {
    expect(directImportSpecifiers('await import("./dynamic");')).toEqual([
      "./dynamic",
    ]);

    const violations = typeScriptFiles.flatMap((file) => {
      const relative = repoPath(file);
      if (isDesktopTauriPath(relative)) {
        return [];
      }
      return directImportSpecifiers(readFileSync(file, "utf8"))
        .filter(isTauriSpecifier)
        .map((specifier) => `${relative} imports ${specifier}`);
    });

    expect(violations).toEqual([]);
  });

  test("tauriBackend is referenced only by desktop composition and its adapter", () => {
    const files = [
      ...typeScriptFilesUnder(srcRoot),
      ...typeScriptFilesUnder(websiteSrcRoot),
    ];
    const violations = files.flatMap((file) => {
      const relative = repoPath(file);
      const allowed =
        relative === "src/lib/backend/tauri-backend.ts" ||
        relative === "src/main.tsx" ||
        relative.startsWith("src/platform/tauri/");
      if (allowed) {
        return [];
      }
      return stripComments(readFileSync(file, "utf8")).match(/\btauriBackend\b/)
        ? [relative]
        : [];
    });

    expect(violations).toEqual([]);
  });

  test("shared app entrypoints have no static transitive edge to @tauri-apps", () => {
    expect(
      staticImportSpecifiers(
        'import {\n  value\n} from "./value";\nimport "./side-effect";\nexport * from "./reexport";',
      ),
    ).toEqual(["./value", "./side-effect", "./reexport"]);
    expect(
      findStaticTauriEdges(path.join(srcRoot, "lib/backend/tauri-backend.ts")),
    ).toContain(
      "src/lib/tauri/invoke.ts statically imports @tauri-apps/api/core",
    );

    const entries = [
      path.join(srcRoot, "App.tsx"),
      path.join(websiteSrcRoot, "AppPreview.tsx"),
    ];
    const violations = entries.flatMap((entry) =>
      findStaticTauriEdges(entry).map(
        (violation) => `${repoPath(entry)}: ${violation}`,
      ),
    );

    expect(violations).toEqual([]);
  });

  test("pure Rust domain modules have no Tauri dependency", () => {
    const domainDirectories = [
      "audio",
      "cache",
      "remote",
      "separator",
      "services",
    ];
    const domainFiles = [
      "app_events.rs",
      "async_util.rs",
      path.join("catalog", "plugin.rs"),
      path.join("catalog", "reveal.rs"),
    ];
    const rustExtensions = new Set([".rs"]);
    const files = [
      ...domainDirectories.flatMap((directory) =>
        walkFiles(path.join(rustRoot, directory), rustExtensions),
      ),
      ...domainFiles.map((file) => path.join(rustRoot, file)),
    ].filter((file) => existsSync(file) && !isRustTestFile(file));

    const violations = files.flatMap((file) =>
      readFileSync(file, "utf8")
        .split("\n")
        .flatMap((line, index) =>
          /tauri::|tauri_plugin_/.test(line)
            ? [`${repoPath(file)}:${index + 1}: ${line.trim()}`]
            : [],
        ),
    );

    expect(violations).toEqual([]);
  });
});
