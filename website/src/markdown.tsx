import type { ReactNode } from "react";
import { withBase } from "./document-route";

export interface Section {
  heading: string;
  /** Anchor and short label from a `<!-- nav: id Label -->` line. */
  nav?: { id: string; label: string };
  body: Block[];
}

export type Block =
  | { type: "heading"; value: string }
  | { type: "paragraph"; value: string }
  | { type: "list"; values: string[] };

/** Reads the Markdown the site's documents use. */
export function parseMarkdown(markdown: string) {
  const source = markdown.replace(/^---\r?\n[\s\S]*?\r?\n---\r?\n/, "").trim();
  let title = "";
  const intro: Block[] = [];
  const sections: Section[] = [];

  for (const chunk of source.split(/\r?\n(?:\s*\r?\n)+/)) {
    const section = sections.at(-1);
    const body = section?.body ?? intro;
    const heading = /^(#{1,3})\s+(.+)$/.exec(chunk);
    const nav = /^<!-- nav: (\S+) (.+) -->$/.exec(chunk);
    if (heading?.[1] === "#") title = heading[2];
    else if (heading?.[1] === "##") {
      sections.push({ heading: heading[2], body: [] });
    } else if (heading) body.push({ type: "heading", value: heading[2] });
    else if (nav && section) section.nav = { id: nav[1], label: nav[2] };
    else {
      const lines = chunk.split(/\r?\n/).map((line) => line.trim());
      const items = lines.filter((line) => line.startsWith("- "));
      if (items.length === lines.length) {
        body.push({ type: "list", values: items.map((item) => item.slice(2)) });
      } else body.push({ type: "paragraph", value: lines.join(" ") });
    }
  }
  return { title, intro, sections };
}

export function Inline({ of }: { of: string }): ReactNode {
  return of
    .split(/(\[[^\]]+\]\([^)]*\)|\*\*[^*]+\*\*|`[^`]+`)/g)
    .map((part, index) => {
      const link = /^\[([^\]]+)\]\(([^)]*)\)$/.exec(part);
      if (link) {
        // GitHub reads the same files, where /privacy has no trailing slash.
        const href = /^\/[^.]*[^/]$/.test(link[2]) ? `${link[2]}/` : link[2];
        return (
          <a href={withBase(href)} key={index}>
            {link[1]}
          </a>
        );
      }
      if (part.startsWith("**")) {
        return <strong key={index}>{part.slice(2, -2)}</strong>;
      }
      if (part.startsWith("`")) {
        return <code key={index}>{part.slice(1, -1)}</code>;
      }
      return part;
    });
}

export function Blocks({ of }: { of: Block[] }) {
  return of.map((block, index) => {
    switch (block.type) {
      case "heading":
        return <h3 key={index}>{block.value}</h3>;
      case "list":
        return (
          <ul key={index}>
            {block.values.map((item) => (
              <li key={item}>
                <Inline of={item} />
              </li>
            ))}
          </ul>
        );
      case "paragraph":
        return (
          <p key={index}>
            <Inline of={block.value} />
          </p>
        );
    }
  });
}
