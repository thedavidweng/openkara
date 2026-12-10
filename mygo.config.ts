export default ({ command }: { command: string }) => ({
  name: "OpenKara",
  identifier: "com.openkara.desktop",
  slug: "openkara",
  version: "0.23.0",
  icon: "build/icon.png",
  urlSchemes: ["openkara"],
  updates: {
    publicKey: "Ykj6GObFAitTNBjip51D96NsOrUx1aUbP9j5yy+cJ8s=",
    github: "thedavidweng/openkara",
  },
  macos: {
    icon: "build/icon.icns",
    minimumSystemVersion: "14.0",
  },
  linux: {
    webview: true,
    categories: ["Audio", "Music", "AudioVideo"],
  },
})
