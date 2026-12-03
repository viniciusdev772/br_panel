"use client";

import { Button } from "@heroui/react";
import { Moon, Sun } from "lucide-react";
import { useEffect, useState } from "react";

type Mode = "light" | "dark";

function current(): Mode {
  const el = document.documentElement;
  if (el.classList.contains("dark")) return "dark";
  if (el.classList.contains("light")) return "light";
  return window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
}

/** ThemeToggle flips light/dark and remembers it (public/theme.js applies it before paint). */
export function ThemeToggle() {
  const [mode, setMode] = useState<Mode>("light");
  useEffect(() => setMode(current()), []);

  const flip = () => {
    const next: Mode = mode === "dark" ? "light" : "dark";
    const el = document.documentElement;
    el.classList.remove("light", "dark");
    el.classList.add(next);
    el.setAttribute("data-theme", next);
    try {
      localStorage.setItem("brp-theme", next);
    } catch {
      // private mode: the choice lasts for this page only
    }
    setMode(next);
  };

  return (
    <Button isIconOnly variant="ghost" size="sm" aria-label={mode === "dark" ? "Usar tema claro" : "Usar tema escuro"} onPress={flip}>
      {mode === "dark" ? <Sun className="size-4" /> : <Moon className="size-4" />}
    </Button>
  );
}
