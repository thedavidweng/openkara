// Bridge for installed Tauri builds (0.22.x and earlier); delete once those installs are gone.
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import path from "node:path";

const distDir = path.resolve(process.argv[2] ?? "dist");
const outDir = path.resolve(process.argv[3] ?? "dist/tauri-bridge");
const config = await readFile("mygo.config.ts", "utf8");
const version = config.match(/^\s*version:\s*"([^"]+)"/m)?.[1];
if (!version) {
  throw new Error("Could not read version from mygo.config.ts");
}
const tag = `v${version}`;

const targets = [
  { goarch: "arm64", updaterArch: "aarch64" },
  { goarch: "amd64", updaterArch: "x86_64" },
];

await mkdir(outDir, { recursive: true });
const platforms = {};

for (const target of targets) {
  const platformDir = path.join(distDir, `darwin-${target.goarch}`);
  const appPath = path.join(platformDir, "OpenKara.app");
  if (!existsSync(appPath)) {
    throw new Error(`Missing notarized app bundle: ${appPath}`);
  }

  const name = `OpenKara_${version}_darwin-${target.updaterArch}.app.tar.gz`;
  const archivePath = path.join(outDir, name);
  execFileSync("tar", ["-czf", archivePath, "-C", platformDir, "OpenKara.app"]);

  const entries = execFileSync("tar", ["-tzf", archivePath], {
    encoding: "utf8",
  }).split("\n");
  if (
    entries[0] !== "OpenKara.app/" ||
    !entries.includes("OpenKara.app/Contents/Info.plist") ||
    entries.some((entry) => entry.startsWith("/") || entry.startsWith("../"))
  ) {
    throw new Error(`${name} does not contain OpenKara.app at the archive root`);
  }

  execFileSync(
    "npx",
    [
      "--yes",
      "@tauri-apps/cli@2.13.0",
      "signer",
      "sign",
      "--app-version",
      version,
      archivePath,
    ],
    { stdio: ["ignore", "inherit", "inherit"] },
  );

  const signature = (await readFile(`${archivePath}.sig`, "utf8")).trim();
  const signedComment = Buffer.from(signature, "base64").toString("utf8");
  if (!signedComment.includes(`version:${version}`)) {
    throw new Error(`${name}.sig is not bound to version ${version}`);
  }

  platforms[`darwin-${target.updaterArch}`] = {
    signature,
    url: `https://github.com/thedavidweng/OpenKara/releases/download/${tag}/${name}`,
  };
}

const manifest = {
  version,
  platforms,
};
await writeFile(
  path.join(outDir, "latest.json"),
  `${JSON.stringify(manifest, null, 2)}\n`,
  "utf8",
);
console.log(`Built Tauri updater bridge in ${outDir}`);
