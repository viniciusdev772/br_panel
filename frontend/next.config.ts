import type { NextConfig } from "next";

// The panel serves this build from its own binary (docs/adr/0009): a static export under /app,
// no Node server. In development `next dev` forwards the panel's own routes to a local panel
// (`make run`, 127.0.0.1:8080) so the same fetch() calls work in both.
const dev = process.env.NODE_ENV === "development";
const panel = "http://127.0.0.1:8080";

const config: NextConfig = {
  output: dev ? undefined : "export",
  basePath: "/app",
  trailingSlash: true,
  images: { unoptimized: true },
  reactStrictMode: true,
  productionBrowserSourceMaps: false,
  poweredByHeader: false,
  experimental: { optimizePackageImports: ["@heroui/react", "lucide-react"] },
  ...(dev && {
    async rewrites() {
      return ["/api/:path*", "/login", "/logout", "/setup", "/apps/:path*", "/databases/:path*", "/settings", "/cli/:path*", "/templates/:path*", "/github/:path*", "/docker/:path*", "/notify/:path*", "/backup-targets/:path*", "/cache/:path*", "/tools/:path*"].map(
        (source) => ({ source, destination: panel + source, basePath: false as const }),
      );
    },
  }),
};

export default config;
