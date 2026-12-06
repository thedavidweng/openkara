// The Linux Rust test job runs the unit tests of every module that
// src-tauri/src/lib.rs compiles only with the automation-smoke feature. The
// default-feature test run never builds those modules, so a failing test in
// one of them would otherwise stay hidden.

import { readdirSync, readFileSync } from "node:fs";
import { join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, test } from "vite-plus/test";

const projectRoot = fileURLToPath(new URL("../..", import.meta.url));
const workflow = readFileSync(
  join(projectRoot, ".github/workflows/ci.yml"),
  "utf8",
);
const crateSource = join(projectRoot, "src-tauri/src");
const crateRoot = join(crateSource, "lib.rs");

const FEATURE = '"automation-smoke"';
const STEP_NAME = "Run automation-smoke module tests";
const ATTRIBUTE_RUN = String.raw`((?:#\[[^\]]*\]\s*)+)`;
const MOD_ITEM = new RegExp(
  ATTRIBUTE_RUN + String.raw`(?:pub(?:\([^)]*\))?\s+)?mod\s+(\w+)\s*[;{]`,
  "g",
);
const FN_ITEM = new RegExp(
  ATTRIBUTE_RUN +
    String.raw`(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?fn\s+(\w+)`,
  "g",
);
const INNER_CFG = /#!\[cfg\s*\([^\]]*\)\s*\]/g;

function jobSection(id: string): string {
  const start = workflow.search(new RegExp(`^ {2}${id}:[ \\t]*$`, "m"));
  expect(start, `job "${id}" exists`).toBeGreaterThan(-1);
  const rest = workflow.slice(start + 1);
  const next = rest.search(/\n {2}[A-Za-z0-9_-]+:[ \t]*\n/);
  return next === -1 ? rest : rest.slice(0, next);
}

function stepSection(job: string, name: string): string {
  const start = job.indexOf(`- name: ${name}\n`);
  expect(start, `step "${name}" exists`).toBeGreaterThan(-1);
  const rest = job.slice(start + 1);
  const next = rest.search(/\n\s*- name: /);
  return next === -1 ? rest : rest.slice(0, next);
}

function stepRun(step: string): string {
  const match = step.match(/^\s*run: (.+)$/m);
  expect(
    match,
    `step "${STEP_NAME}" has a one-line run command`,
  ).not.toBeNull();
  return match![1].trim();
}

/**
 * Blank out comments so doc comments between attributes do not hide a gate.
 * A small lexer skips string, raw-string and char literals so comment markers
 * inside them are kept, and tracks how deeply block comments nest.
 */
function withoutComments(source: string): string {
  const parts: string[] = [];
  let index = 0;
  const length = source.length;
  let lastOut = "";
  const identBefore = () => /[A-Za-z0-9_]/.test(lastOut);
  const emit = (text: string) => {
    parts.push(text);
    if (text.length > 0) lastOut = text[text.length - 1];
  };
  while (index < length) {
    const char = source[index];
    if (char === "/" && source[index + 1] === "/") {
      const end = source.indexOf("\n", index);
      index = end === -1 ? length : end;
      continue;
    }
    if (char === "/" && source[index + 1] === "*") {
      let depth = 0;
      while (index < length) {
        if (source.startsWith("/*", index)) {
          depth += 1;
          index += 2;
        } else if (source.startsWith("*/", index)) {
          depth -= 1;
          index += 2;
          if (depth === 0) break;
        } else {
          index += 1;
        }
      }
      emit(" ");
      continue;
    }
    const rawPrefix =
      !identBefore() &&
      (() => {
        let cursor = index;
        if (source[cursor] === "b" && source[cursor + 1] === "r") cursor += 2;
        else if (source[cursor] === "r") cursor += 1;
        else return null;
        while (source[cursor] === "#") cursor += 1;
        if (source[cursor] !== '"') return null;
        return {
          prefixLength: cursor - index + 1,
          terminator: `"${source.slice(index, cursor).replace(/^[br]+/, "")}`,
        };
      })();
    if (rawPrefix) {
      let end = index + rawPrefix.prefixLength;
      while (end < length && !source.startsWith(rawPrefix.terminator, end)) {
        end += 1;
      }
      end = Math.min(end + rawPrefix.terminator.length, length);
      emit(source.slice(index, end));
      index = end;
      continue;
    }
    const byteString =
      !identBefore() && char === "b" && source[index + 1] === '"';
    if (char === '"' || byteString) {
      let end = index + (byteString ? 2 : 1);
      while (end < length) {
        if (source[end] === "\\") end += 2;
        else if (source[end] === '"') {
          end += 1;
          break;
        } else end += 1;
      }
      emit(source.slice(index, end));
      index = end;
      continue;
    }
    if (char === "'") {
      const charLiteral = source
        .slice(index, index + 12)
        .match(/^'(?:\\(?:x[0-9a-fA-F]{2}|u\{[0-9a-fA-F]{1,6}\}|.)|[^\\'])'/u);
      if (charLiteral) {
        emit(charLiteral[0]);
        index += charLiteral[0].length;
        continue;
      }
    }
    emit(char);
    index += 1;
  }
  return parts.join("");
}

/** Remove every `not(...)` group, so only positive cfg predicates remain. */
function withoutNegations(predicate: string): string {
  let kept = "";
  let index = 0;
  while (index < predicate.length) {
    const negation = /^not\s*\(/.exec(predicate.slice(index));
    if (negation && !/\w/.test(predicate[index - 1] ?? "")) {
      let depth = 0;
      let end = index + negation[0].length - 1;
      for (; end < predicate.length; end += 1) {
        if (predicate[end] === "(") depth += 1;
        if (predicate[end] === ")" && --depth === 0) break;
      }
      index = end + 1;
      continue;
    }
    kept += predicate[index];
    index += 1;
  }
  return kept;
}

/** Split a comma-separated attribute body at its top-level commas. */
function splitTopLevel(body: string): string[] {
  const parts: string[] = [];
  let depth = 0;
  let start = 0;
  for (let index = 0; index < body.length; index += 1) {
    const char = body[index];
    if (char === "(") depth += 1;
    if (char === ")") depth -= 1;
    if (char === "," && depth === 0) {
      parts.push(body.slice(start, index));
      start = index + 1;
    }
  }
  parts.push(body.slice(start));
  return parts.map((part) => part.trim());
}

/**
 * The attributes a `cfg_attr` applies, without its predicate, so `cfg(test)`
 * in either position is not mistaken for the `test` attribute itself.
 */
function appliedAttributes(attribute: string): string[] {
  const inner = attribute.match(/^#!?\[cfg_attr\s*\(([\s\S]*)\)\s*\]$/)?.[1];
  if (inner === undefined) return [];
  const parts = splitTopLevel(inner);
  return parts.slice(1);
}

/** The leading name of an applied attribute, ignoring any arguments. */
function attributeName(applied: string): string {
  return applied.match(/^(\w+)/)?.[1] ?? "";
}

/**
 * True when an attribute compiles its item only with the feature enabled, or
 * a `cfg_attr` applies `ignore` or `test` under the feature either way round:
 * `#[cfg_attr(not(feature = "automation-smoke"), ignore)]` on a test means no
 * CI run selects it, the same as a positive gate.
 */
function requiresFeature(attribute: string): boolean {
  const cfg = attribute.match(/^#!?\[cfg\s*\(([\s\S]*)\)\s*\]$/);
  if (cfg !== null) return withoutNegations(cfg[1]).includes(FEATURE);
  const cfgAttr = attribute.match(/^#!?\[cfg_attr\s*\(([\s\S]*)\)\s*\]$/);
  if (cfgAttr !== null) {
    const predicate = splitTopLevel(cfgAttr[1])[0];
    return (
      predicate.includes(FEATURE) &&
      appliedAttributes(attribute).some((applied) =>
        ["ignore", "test"].includes(attributeName(applied)),
      )
    );
  }
  return false;
}

function attributes(run: string): string[] {
  return run.match(/#\[[^\]]*\]/g) ?? [];
}

function gatedModules(source: string): string[] {
  return [...withoutComments(source).matchAll(MOD_ITEM)]
    .filter((match) => attributes(match[1]).some(requiresFeature))
    .map((match) => match[2]);
}

function gatedTestFunctions(source: string): string[] {
  return [...withoutComments(source).matchAll(FN_ITEM)]
    .filter((match) => {
      const list = attributes(match[1]);
      return (
        list.some(requiresFeature) &&
        list.some(
          (attribute) =>
            /^#\[(?:\w+::)*test\b/.test(attribute) ||
            appliedAttributes(attribute).some(
              (applied) => attributeName(applied) === "test",
            ),
        )
      );
    })
    .map((match) => match[2]);
}

function fileGates(source: string): boolean {
  return (withoutComments(source).match(INNER_CFG) ?? []).some(requiresFeature);
}

function rustFilesBelowCrateRoot(): string[] {
  return readdirSync(crateSource, { recursive: true, encoding: "utf8" })
    .filter((path) => path.endsWith(".rs"))
    .map((path) => join(crateSource, path))
    .filter((path) => path !== crateRoot)
    .sort();
}

function nextestFilter(command: string): RegExp {
  const expression = command.match(/-E '([^']+)'/);
  expect(expression, "the command has a nextest filter").not.toBeNull();
  const pattern = expression![1].match(/^test\(\/(.+)\/\)$/);
  expect(pattern, "the filter is a single test-name regex").not.toBeNull();
  return new RegExp(pattern![1]);
}

describe("automation-smoke module tests in CI", () => {
  const job = jobSection("rust-test");
  const step = stepSection(job, STEP_NAME);
  const command = stepRun(step);
  const gatedAtCrateRoot = gatedModules(readFileSync(crateRoot, "utf8"));

  test("lib.rs gates modules behind automation-smoke", () => {
    expect(gatedAtCrateRoot).toContain("runtime_bootstrap_regression");
  });

  test("the module scan reads every gate form and ignores negated gates", () => {
    const source = [
      '#[cfg(feature = "automation-smoke")] pub mod plain;',
      '#[cfg(all(feature = "automation-smoke", unix))] mod combined;',
      '#[cfg(all(feature = "automation-smoke", not(windows)))] mod partly_negated;',
      '#[cfg(feature = "automation-smoke")]\n#[path = "x.rs"]\npub(crate) mod with_path;',
      '#[cfg(feature = "automation-smoke")]\n/// Docs.\npub(in crate::x) mod documented;',
      '#[cfg(feature = "automation-smoke")] pub mod inline { fn f() {} }',
      '#[cfg(all(test, feature = "automation-smoke"))] mod tests;',
      '#[cfg(not(feature = "automation-smoke"))] mod negated;',
      '#[cfg(not(all(unix, feature = "automation-smoke")))] mod negated_all;',
      '#[cfg_attr(feature = "automation-smoke", path = "y.rs")] mod attr_only;',
      '// #[cfg(feature = "automation-smoke")] mod commented;',
      "#[cfg(test)] mod ungated;",
    ].join("\n");
    expect(gatedModules(source)).toEqual([
      "plain",
      "combined",
      "partly_negated",
      "with_path",
      "documented",
      "inline",
      "tests",
    ]);
  });

  test("comment markers inside literals do not hide a gate", () => {
    const source = [
      'const URL: &str = "http://x";',
      "// not a comment inside the string above",
      '#[cfg(feature = "automation-smoke")] mod with_url_string;',
      'const RANGE: &str = "bytes 0-0/*";',
      '#[cfg(feature = "automation-smoke")] mod after_block_start;',
      "/* outer /* inner */ still comment */",
      '#[cfg(feature = "automation-smoke")] mod after_nested;',
      'const RAW: &str = r#"with // and /* inside"#;',
      '#[cfg(feature = "automation-smoke")] mod after_raw;',
      "const CH: char = '/';",
      '#[cfg(feature = "automation-smoke")] mod after_char;',
      "const CHARS: [char; 2] = ['🦀','\"'];",
      '#[cfg(feature = "automation-smoke")] mod after_unicode_char;',
    ].join("\n");
    expect(gatedModules(source)).toEqual([
      "with_url_string",
      "after_block_start",
      "after_nested",
      "after_raw",
      "after_char",
      "after_unicode_char",
    ]);
  });

  test("cfg_attr applying ignore or test under the feature is a gate", () => {
    const source = [
      '#[cfg_attr(not(feature = "automation-smoke"), ignore)]',
      "#[test]",
      "fn ignored_without_feature() {}",
      '#[cfg_attr(feature = "automation-smoke", ignore)]',
      "#[test]",
      "fn ignored_with_feature() {}",
      '#[cfg_attr(not(feature = "automation-smoke"), test)]',
      "fn test_attr_only() {}",
      '#[cfg_attr(not(feature = "other"), ignore)]',
      "#[test]",
      "fn other_feature() {}",
      '#[cfg_attr(feature = "automation-smoke", cfg(test))]',
      "#[test]",
      "fn cfg_test_argument_is_not_a_gate() {}",
      '#[cfg(feature = "automation-smoke")]',
      "#[cfg_attr(not(test), allow(dead_code))]",
      "fn predicate_test_is_not_a_test() {}",
    ].join("\n");
    expect(gatedTestFunctions(source)).toEqual([
      "ignored_without_feature",
      "ignored_with_feature",
      "test_attr_only",
    ]);
  });

  test("the Linux Rust job builds the lib tests with the feature", () => {
    expect(command).toMatch(/^cargo nextest run /);
    expect(command).toContain(" --lib ");
    expect(command).toContain(" --features automation-smoke ");
  });

  test("the step always runs and its failure fails the job", () => {
    expect(step).not.toMatch(/^\s*if:/m);
    expect(step).not.toMatch(/^\s*continue-on-error:/m);
    expect(job).not.toMatch(/^ {4}continue-on-error:/m);
  });

  test("the filter selects every module gated in lib.rs", () => {
    const filter = nextestFilter(command);
    for (const module of gatedAtCrateRoot) {
      expect(filter.test(`${module}::tests::example`), module).toBe(true);
    }
  });

  test("the filter leaves default-feature modules to the main test run", () => {
    const filter = nextestFilter(command);
    for (const module of [
      "remote",
      "separator",
      "commands::runtime_bootstrap",
    ]) {
      expect(filter.test(`${module}::tests::example`), module).toBe(false);
    }
  });

  test("no module or test is gated below the crate root", () => {
    const findings = rustFilesBelowCrateRoot().flatMap((path) => {
      const source = readFileSync(path, "utf8");
      const file = relative(projectRoot, path);
      return [
        ...gatedModules(source).map((name) => `${file}: mod ${name}`),
        ...gatedTestFunctions(source).map((name) => `${file}: test fn ${name}`),
        ...(fileGates(source) ? [`${file}: #![cfg] on the whole file`] : []),
      ];
    });
    expect(
      findings,
      "The CI filter in the step " +
        `"${STEP_NAME}" anchors on modules at the crate root, so an item gated ` +
        "behind automation-smoke below src-tauri/src/lib.rs never runs in CI. " +
        "Give it its own entry in that filter, then update this test to " +
        "expect it.",
    ).toEqual([]);
  });
});
