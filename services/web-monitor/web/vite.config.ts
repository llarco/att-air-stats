import fs from "node:fs";
import path from "node:path";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

/**
 * Bazel sandboxes expose input sources as symlinks, which @tailwindcss/oxide's
 * directory walker skips. Dereference HTML/TS/TSX sources into a real directory
 * so Tailwind v4 scans every utility class deterministically inside Bazel.
 */
function bazelTailwindSources(): Plugin {
  const materialize = (root: string) => {
    const outRoot = path.join(root, "__tw_scan");
    fs.rmSync(outRoot, { recursive: true, force: true });
    const copyTree = (srcDir: string, dstDir: string) => {
      fs.mkdirSync(dstDir, { recursive: true });
      for (const entry of fs.readdirSync(srcDir, { withFileTypes: true })) {
        if (entry.name === "gen" || entry.name === "node_modules") continue;
        const srcPath = path.join(srcDir, entry.name);
        const dstPath = path.join(dstDir, entry.name);
        const st = fs.statSync(srcPath);
        if (st.isDirectory()) {
          copyTree(srcPath, dstPath);
        } else if (/\.(tsx?|html)$/.test(entry.name)) {
          fs.writeFileSync(dstPath, fs.readFileSync(srcPath));
        }
      }
    };
    const indexHtml = path.join(root, "index.html");
    if (fs.existsSync(indexHtml)) {
      fs.mkdirSync(outRoot, { recursive: true });
      fs.writeFileSync(path.join(outRoot, "index.html"), fs.readFileSync(indexHtml));
    }
    const srcDir = path.join(root, "src");
    if (fs.existsSync(srcDir)) {
      copyTree(srcDir, path.join(outRoot, "src"));
    }
  };

  return {
    name: "bazel-tailwind-sources",
    enforce: "pre",
    configResolved(config) {
      materialize(config.root);
    },
  };
}

export default defineConfig({
  base: "./",
  plugins: [bazelTailwindSources(), react(), tailwindcss()],
  build: {
    outDir: "dist",
    emptyOutDir: true,
    sourcemap: false,
  },
  server: {
    proxy: {
      "/monitoring.v1.MonitoringService": "http://localhost:8080",
    },
  },
});
