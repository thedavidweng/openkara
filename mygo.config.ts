export default ({ command }: { command: string }) => ({
  name: "OpenKara",
  identifier: "com.openkara.desktop",
  slug: "openkara",
  version: "0.23.0",
  urlSchemes: ["openkara"],
  macos: {
    minimumSystemVersion: "14.0",
  },
  linux: {
    webview: true,
    categories: ["Audio", "Music", "AudioVideo"],
  },
  updates: {
    github: "thedavidweng/OpenKara",
  },
})
