import { beforeEach, vi } from "vite-plus/test";
import { setDefaultBackend } from "@/lib/backend";
import { createMockBackend } from "@/lib/backend/mock-backend";

vi.mock("lyric-romanizer", () => ({
  createRomanizer: () => ({
    romanizeLines: async (lines: string[]) => ({
      script: "latin",
      lines,
    }),
    warmup: async () => {},
  }),
  isLatinScript: () => true,
  detectScript: () => "latin" as const,
}));

beforeEach(() => {
  setDefaultBackend(createMockBackend());
});
