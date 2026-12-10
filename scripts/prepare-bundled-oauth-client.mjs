import fs from "node:fs/promises";
import path from "node:path";

const outputDir = path.resolve("build/oauth");
const googleOutputPath = path.join(outputDir, "google-drive-client.json");
const dropboxOutputPath = path.join(outputDir, "dropbox-client.json");
const googleJsonEnv = process.env.OPENKARA_GOOGLE_DRIVE_OAUTH_CLIENT_JSON;
const googlePathEnv = process.env.OPENKARA_GOOGLE_DRIVE_OAUTH_CLIENT_JSON_PATH;
const dropboxAppKeyEnv = process.env.OPENKARA_DROPBOX_APP_KEY;
const dropboxAppSecretEnv = process.env.OPENKARA_DROPBOX_APP_SECRET;

async function loadGoogleSourceJson() {
  if (googleJsonEnv?.trim()) {
    return googleJsonEnv;
  }
  if (googlePathEnv?.trim()) {
    return fs.readFile(path.resolve(googlePathEnv), "utf8");
  }
  return null;
}

function normalizeGoogleClient(raw) {
  const parsed = JSON.parse(raw);
  const installed = parsed?.installed;
  const clientId = installed?.client_id;
  const clientSecret = installed?.client_secret;

  if (typeof clientId !== "string" || clientId.trim().length === 0) {
    throw new Error(
      "Google OAuth client JSON must include installed.client_id for Desktop app credentials.",
    );
  }

  return {
    installed: {
      client_id: clientId.trim(),
      ...(typeof clientSecret === "string" && clientSecret.trim().length > 0
        ? { client_secret: clientSecret.trim() }
        : {}),
    },
  };
}

function normalizeDropboxClient() {
  if (!dropboxAppKeyEnv?.trim()) {
    return null;
  }

  return {
    app_key: dropboxAppKeyEnv.trim(),
    ...(typeof dropboxAppSecretEnv === "string" &&
    dropboxAppSecretEnv.trim().length > 0
      ? { app_secret: dropboxAppSecretEnv.trim() }
      : {}),
  };
}

async function writeOrRemove(outputPath, value, absentMessage) {
  if (value === null) {
    await fs.rm(outputPath, { force: true });
    console.log(absentMessage);
    return;
  }
  await fs.writeFile(outputPath, `${JSON.stringify(value)}\n`, "utf8");
  console.log(`Prepared ${path.relative(process.cwd(), outputPath)}`);
}

async function main() {
  await fs.mkdir(outputDir, { recursive: true });
  const rawGoogle = await loadGoogleSourceJson();
  await writeOrRemove(
    googleOutputPath,
    rawGoogle === null ? null : normalizeGoogleClient(rawGoogle),
    "No bundled Google OAuth client configured; builds will use runtime env vars.",
  );
  await writeOrRemove(
    dropboxOutputPath,
    normalizeDropboxClient(),
    "No bundled Dropbox OAuth client configured; builds will use runtime env vars.",
  );
}

main().catch((error) => {
  console.error(error instanceof Error ? error.message : String(error));
  process.exit(1);
});
