import { existsSync, readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { parseSync, Visitor } from "oxc-parser";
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

function isScriptTestFile(file: string): boolean {
  return /\.(test|spec)\.[jt]sx?$/.test(file);
}

function isRustTestFile(file: string): boolean {
  const normalized = file.split(path.sep).join("/");
  return (
    /(?:^|\/)tests\//.test(normalized) ||
    /(?:^|\/)(?:tests|[^/]+_tests)\.rs$/.test(normalized)
  );
}

function parseModule(source: string, file: string) {
  const parsed = parseSync(file, source);
  if (parsed.errors.length > 0) {
    throw new Error(
      `${file}: ${parsed.errors.map((error) => error.message).join("; ")}`,
    );
  }
  return parsed.program;
}

function importSpecifiers(
  source: string,
  file: string,
  includeDynamic = false,
): string[] {
  const values: string[] = [];
  function record(value: string | null | undefined) {
    if (typeof value === "string") values.push(value);
  }
  new Visitor({
    ImportDeclaration(node) {
      record(node.source.value);
    },
    ExportNamedDeclaration(node) {
      record(node.source?.value);
    },
    ExportAllDeclaration(node) {
      record(node.source.value);
    },
    ImportExpression({ source: request }) {
      if (!includeDynamic) return;
      if (request.type === "Literal" && typeof request.value === "string") {
        record(request.value);
      } else if (
        request.type === "TemplateLiteral" &&
        request.expressions.length === 0
      ) {
        record(request.quasis[0]?.value.cooked);
      }
    },
    TSImportType(node) {
      if (includeDynamic) record(node.source.value);
    },
  }).visit(parseModule(source, file));
  return values;
}

function mentionsTauriBackend(source: string, file: string): boolean {
  let found = false;
  new Visitor({
    Identifier(node) {
      if (node.name === "tauriBackend") found = true;
    },
  }).visit(parseModule(source, file));
  return found;
}

function isTauriSpecifier(specifier: string): boolean {
  return specifier === "@tauri-apps" || specifier.startsWith("@tauri-apps/");
}

const scriptExtensions = new Set([".ts", ".tsx", ".js", ".jsx"]);

function scriptFilesUnder(root: string): string[] {
  return walkFiles(root, scriptExtensions).filter(
    (file) => !isScriptTestFile(file),
  );
}

const scriptFiles = [
  ...scriptFilesUnder(srcRoot),
  ...scriptFilesUnder(websiteSrcRoot),
];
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

function directTauriViolations(
  readSource = (file: string) => readFileSync(file, "utf8"),
): string[] {
  return scriptFiles.flatMap((file) => {
    const relative = repoPath(file);
    if (isDesktopTauriPath(relative)) return [];
    return importSpecifiers(readSource(file), file, true)
      .filter(isTauriSpecifier)
      .map((specifier) => `${relative} imports ${specifier}`);
  });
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

    for (const specifier of importSpecifiers(
      readFileSync(file, "utf8"),
      file,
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
  test("parses literal dynamic imports with options, not lookalike text", () => {
    const source = [
      'const ignored = "import(\\"@tauri-apps/ignored\\")";',
      '// import("@tauri-apps/comment")',
      'const view = <button onClick={() => import("@tauri-apps/api/core", {})} />;',
      "import(`@tauri-apps/plugin-dialog`);",
      "import(variable);",
      'type NativeWindow = import("@tauri-apps/api/window").Window;',
    ].join("\n");
    expect(importSpecifiers(source, "fixture.tsx")).toEqual([]);
    expect(importSpecifiers(source, "fixture.tsx", true)).toEqual([
      "@tauri-apps/api/core",
      "@tauri-apps/plugin-dialog",
      "@tauri-apps/api/window",
    ]);
  });

  test("checks website source while permitting explicit desktop adapters", () => {
    const preview = path.join(websiteSrcRoot, "AppPreview.tsx");
    const desktop = path.join(srcRoot, "lib/tauri/invoke.ts");
    const injected = 'void import("@tauri-apps/api/core", {});';
    expect(
      directTauriViolations((file) =>
        file === preview || file === desktop ? injected : "",
      ),
    ).toEqual(["website/src/AppPreview.tsx imports @tauri-apps/api/core"]);
  });

  test("JavaScript and TypeScript import @tauri-apps only in desktop adapters", () => {
    expect(directTauriViolations()).toEqual([]);
  });

  test("tauriBackend is referenced only by desktop composition and its adapter", () => {
    const violations = scriptFiles.flatMap((file) => {
      const relative = repoPath(file);
      const allowed =
        relative === "src/lib/backend/tauri-backend.ts" ||
        relative === "src/main.tsx" ||
        relative.startsWith("src/platform/tauri/");
      if (allowed) {
        return [];
      }
      return mentionsTauriBackend(readFileSync(file, "utf8"), file)
        ? [relative]
        : [];
    });

    expect(violations).toEqual([]);
  });

  test("shared app entrypoints have no static transitive edge to @tauri-apps", () => {
    expect(
      importSpecifiers(
        'import {\n  value\n} from "./value";\nimport "./side-effect";\nexport * from "./reexport";',
        "fixture.ts",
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
