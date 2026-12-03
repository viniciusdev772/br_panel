"use client";

import { Button } from "@heroui/react";
import { Search, Sparkles } from "lucide-react";
import dynamic from "next/dynamic";
import { useEffect, useState } from "react";
import { OPEN_ASSISTANT, OPEN_PALETTE } from "@/lib/events";

// The palette (Ctrl+K) and the assistant drawer are big and most visits never open them, so their
// code is only downloaded on first use. The buttons below are light: they just dispatch the window
// event; LazyOverlays hears the first one, loads the component and mounts it already open.

const loadPalette = () => import("./command-palette").then((m) => m.CommandPalette);
const loadAssistant = () => import("./assistant").then((m) => m.AssistantDrawer);
const Palette = dynamic(loadPalette, { ssr: false });
const Assistant = dynamic(loadAssistant, { ssr: false });

/** LazyOverlays mounts the palette and the assistant on first use. Mount it once, in the shell. */
export function LazyOverlays() {
  const [palette, setPalette] = useState(false);
  const [assistant, setAssistant] = useState(false);

  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPalette(true);
      }
    };
    const openPalette = () => setPalette(true);
    const openAssistant = () => setAssistant(true);
    window.addEventListener("keydown", key);
    window.addEventListener(OPEN_PALETTE, openPalette);
    window.addEventListener(OPEN_ASSISTANT, openAssistant);
    return () => {
      window.removeEventListener("keydown", key);
      window.removeEventListener(OPEN_PALETTE, openPalette);
      window.removeEventListener(OPEN_ASSISTANT, openAssistant);
    };
  }, []);

  // Only the first press reaches here before the component exists; from then on the component
  // handles its own events and key (startOpen is read once, at mount).
  return (
    <>
      {palette && <Palette startOpen />}
      {assistant && <Assistant startOpen />}
    </>
  );
}

/** PaletteButton is the visible way to open the palette: it shows the shortcut where there is a keyboard. */
export function PaletteButton({ className }: { className?: string }) {
  const [mac, setMac] = useState(false);
  useEffect(() => setMac(/Mac|iPhone|iPad/.test(navigator.platform)), []);
  return (
    <Button
      variant="secondary"
      size="sm"
      className={className}
      onPress={() => window.dispatchEvent(new Event(OPEN_PALETTE))}
      onHoverStart={() => void loadPalette()}
      onFocus={() => void loadPalette()}
      aria-label="Buscar no painel"
    >
      <Search className="size-4" aria-hidden="true" />
      <span className="hidden sm:inline">Buscar</span>
      <span className="hidden text-[12px] text-muted lg:inline" aria-hidden="true">
        {mac ? "⌘K" : "Ctrl K"}
      </span>
    </Button>
  );
}

/** AssistantButton opens the assistant drawer, loaded on first use. */
export function AssistantButton({ className }: { className?: string }) {
  return (
    <Button
      variant="secondary"
      size="sm"
      className={className}
      onPress={() => window.dispatchEvent(new Event(OPEN_ASSISTANT))}
      onHoverStart={() => void loadAssistant()}
      onFocus={() => void loadAssistant()}
      aria-haspopup="dialog"
    >
      <Sparkles className="size-4" aria-hidden="true" />
      Assistente
    </Button>
  );
}
