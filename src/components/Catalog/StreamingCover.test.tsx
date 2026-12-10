// @vitest-environment jsdom
import { cleanup, fireEvent } from "@testing-library/react";
import { afterEach, describe, expect, test } from "vite-plus/test";
import { createTestPlatform, renderWithPlatform } from "@/test-utils/platform";
import { StreamingCover } from "./StreamingCover";

afterEach(cleanup);

const platform = createTestPlatform({
  resolveFileSrc: (key, protocol) => `${protocol}://localhost/${key}`,
});

describe("StreamingCover", () => {
  test("loads host artwork lazily through the source-art protocol", () => {
    const { container } = renderWithPlatform(
      <StreamingCover url="abc123" size={200} />,
      platform,
    );
    const img = container.querySelector("img");
    expect(img?.getAttribute("src")).toBe("source-art://localhost/abc123");
    expect(img?.getAttribute("loading")).toBe("lazy");
    expect(img?.getAttribute("decoding")).toBe("async");
  });

  test("falls back to the neutral tile without a url or after an error", () => {
    const { container, rerender } = renderWithPlatform(
      <StreamingCover url={null} size={200} />,
      platform,
    );
    expect(container.querySelector("img")).toBeNull();
    rerender(<StreamingCover url="abc123" size={200} />);
    fireEvent.error(container.querySelector("img")!);
    expect(container.querySelector("img")).toBeNull();
  });
});
