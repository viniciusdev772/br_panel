import type { Metadata, Viewport } from "next";
import "./globals.css";

export const metadata: Metadata = {
  title: { default: "BR Panel", template: "%s · BR Panel" },
  description: "Publique seus projetos na sua VPS, com endereço próprio e HTTPS.",
  icons: { icon: "/app/icon.svg" },
  robots: { index: false, follow: false },
};

export const viewport: Viewport = {
  width: "device-width",
  initialScale: 1,
  themeColor: [
    { media: "(prefers-color-scheme: light)", color: "#f7faf8" },
    { media: "(prefers-color-scheme: dark)", color: "#0f1712" },
  ],
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="pt-BR" suppressHydrationWarning>
      <head>
        {/* A file, not inline: the panel's CSP only runs scripts from its own origin. */}
        <script src="/app/theme.js" />
      </head>
      <body>{children}</body>
    </html>
  );
}
