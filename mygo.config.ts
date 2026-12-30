export default ({ command }: { command: string }) => ({
  name: "OpenKara",
  identifier: "com.openkara.desktop",
  slug: "openkara",
  version: "0.34.3", // x-release-please-version
  icon: "build/icon.png",
  resources: [
    "build/oauth",
    "build/icon.png",
    ...(process.platform === "darwin" ? ["build/musickit"] : []),
  ], // the update window shows icon.png
  urlSchemes: ["openkara"],
  fileAssociations: [
    {
      ext: ["mp3", "flac", "wav", "ogg", "m4a", "aac", "wma", "opus", "aiff", "aif", "zip"],
      name: "Karaoke Media",
      role: "Viewer",
    },
  ],
  updates: {
    publicKey: "Ykj6GObFAitTNBjip51D96NsOrUx1aUbP9j5yy+cJ8s=",
    github: "thedavidweng/openkara",
  },
  macos: {
    icon: "build/icon.icns",
    minimumSystemVersion: "14.0",
    infoPlist: {
      NSMicrophoneUsageDescription:
        "OpenKara uses the microphone so you can hear your voice with the music. Your voice is not recorded.",
      NSAppleMusicUsageDescription:
        "OpenKara accesses your Music library to browse and play your unencrypted local songs and playlists.",
    },
    entitlements: "build/entitlements.plist",
    ...(process.env.MACOS_PROVISIONING_PROFILE
      ? { provisioningProfile: process.env.MACOS_PROVISIONING_PROFILE }
      : {}),
    signingIdentity: process.env.MACOS_SIGNING_IDENTITY ?? "-",
    ...(process.env.NOTARY_KEYCHAIN
      ? {
          notarize: {
            keychainProfile: "notary",
            keychain: process.env.NOTARY_KEYCHAIN,
          },
        }
      : {}),
  },
  linux: {
    webview: true,
    categories: ["Audio", "Music", "AudioVideo"],
  },
})
