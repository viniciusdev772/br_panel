// Names of the window events that open the two overlays. They live apart from the components so the
// buttons that dispatch them do not pull the (lazily loaded) palette and assistant into every page.

/** Dispatch on window to open the assistant drawer from anywhere. */
export const OPEN_ASSISTANT = "brpanel:assistant";

/** Dispatch on window to open the Ctrl+K palette. */
export const OPEN_PALETTE = "brpanel:palette";
