import type { InvokeCommand } from "@/lib/backend/types";
import type { YoutubeWatchAction, YoutubeWatchMediaState } from "@/types/ipc";

export function createYoutubeWatchCommands(invoke: InvokeCommand) {
  return {
    controlYoutubeWatch: (action: YoutubeWatchAction) =>
      invoke<YoutubeWatchMediaState>("control_youtube_watch", { action }),
  };
}
