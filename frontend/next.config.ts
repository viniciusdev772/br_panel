import type { NextConfig } from "next";

// The panel serves this build from its own binary (docs/adr/0009): a static export at the root, no
// Node server. In development `next dev` forwards the panel's own routes to a local panel
// (`make run`, 127.0.0.1:8080) so the same fetch() calls work in both: everything the interface asks
// for with "Accept: application/json" (reads and actions).
const dev = process.env.NODE_ENV === "development";
const panel = "http://127.0.0.1:8080";

const config: NextConfig = {
  output: dev ? undefined : "export",
  trailingSlash: true,
  images: { unoptimized: true },
  reactStrictMode: true,
  productionBrowserSourceMaps: false,
  poweredByHeader: false,
  experimental: { optimizePackageImports: ["@heroui/react", "lucide-react"] },
  ...(dev && {
    async rewrites() {
      return {
        beforeFiles: [
          { source: "/api/:path*", destination: panel + "/api/:path*" },
          {
            source: "/:path*",
            has: [{ type: "header" as const, key: "accept", value: ".*application/json.*" }],
            destination: panel + "/:path*",
          },
        ],
        afterFiles: [],
        fallback: [],
      };
    },
  }),
};

export default config;
