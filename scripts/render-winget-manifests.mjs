import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { basename, join } from "node:path";

const [version, installerPath, outputDir] = process.argv.slice(2);
if (!version || !installerPath || !outputDir) {
  throw new Error(
    "Usage: node scripts/render-winget-manifests.mjs <version> <installer.exe> <output-dir>",
  );
}

const tag = `v${version}`;
const installerName = basename(installerPath);
const installerUrl = `https://github.com/thedavidweng/OpenKara/releases/download/${tag}/${installerName}`;
const installerSha256 = createHash("sha256")
  .update(readFileSync(installerPath))
  .digest("hex");

const packageIdentifier = "thedavidweng.OpenKara";
const replacements = new Map([
  ["@@PACKAGE_IDENTIFIER@@", packageIdentifier],
  ["@@PACKAGE_VERSION@@", version],
  ["@@PUBLISHER@@", "thedavidweng"],
  ["@@PUBLISHER_URL@@", "https://github.com/thedavidweng"],
  ["@@SUPPORT_URL@@", "https://github.com/thedavidweng/OpenKara/issues"],
  ["@@PACKAGE_URL@@", "https://github.com/thedavidweng/OpenKara"],
  ["@@INSTALLER_URL@@", installerUrl],
  ["@@INSTALLER_SHA256@@", installerSha256],
]);

function renderTemplate(fileName) {
  let output = readFileSync(join("packaging/winget/templates", fileName), "utf8");
  for (const [token, value] of replacements.entries()) {
    output = output.replaceAll(token, value);
  }
  if (output.includes("@@")) {
    throw new Error(`${fileName} has an unrendered placeholder`);
  }
  return output;
}

const manifestDir = join(outputDir, "t", "thedavidweng", "OpenKara", version);
mkdirSync(manifestDir, { recursive: true });
writeFileSync(
  join(manifestDir, `${packageIdentifier}.yaml`),
  renderTemplate("version.yaml"),
);
writeFileSync(
  join(manifestDir, `${packageIdentifier}.locale.en-US.yaml`),
  renderTemplate("defaultLocale.yaml"),
);
writeFileSync(
  join(manifestDir, `${packageIdentifier}.installer.yaml`),
  renderTemplate("installer.yaml"),
);
console.log(manifestDir);
