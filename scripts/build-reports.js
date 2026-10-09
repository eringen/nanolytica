/**
 * Bundles fe_src/reports.ts and fe_src/report-worker.ts via esbuild,
 * and copies Wllama WASM binaries to static/wasm/ so the worker can
 * load them as same-origin assets.
 */

const fs = require('fs');
const path = require('path');
const esbuild = require('esbuild');

const ROOT = path.join(__dirname, '..');
const FE_SRC = path.join(ROOT, 'fe_src');
const STATIC_JS = path.join(ROOT, 'static', 'js');
const STATIC_WASM = path.join(ROOT, 'static', 'wasm');

async function buildBundle(entry, outfile) {
  const inputPath = path.join(FE_SRC, entry);
  if (!fs.existsSync(inputPath)) {
    throw new Error(`Required report entry missing: ${entry}`);
  }
  await esbuild.build({
    entryPoints: [inputPath],
    bundle: true,
    minify: true,
    format: 'iife',
    target: 'es2020',
    outfile: path.join(STATIC_JS, outfile),
    logLevel: 'info',
    // web-llm has a node-only branch that does require('u'+'rl'); the call
    // is never reached in a browser (guarded by typeof document/location),
    // but esbuild constant-folds the string and tries to bundle 'url'.
    // Stub it via alias to a tiny empty shim so the bundle resolves cleanly.
    alias: {
      url: path.join(__dirname, 'esbuild-stub-url.js'),
    },
  });
  const size = fs.statSync(path.join(STATIC_JS, outfile)).size;
  console.log(`  ✓ ${entry} → ${outfile} (${size} bytes)`);
}

function copyWasm() {
  fs.mkdirSync(STATIC_WASM, { recursive: true });
  const wllamaRoot = path.join(ROOT, 'node_modules', '@wllama', 'wllama', 'esm');
  if (!fs.existsSync(wllamaRoot)) {
    throw new Error('Required Wllama runtime missing');
  }
  const variants = ['single-thread', 'multi-thread'];
  for (const v of variants) {
    const src = path.join(wllamaRoot, v, 'wllama.wasm');
    if (!fs.existsSync(src)) throw new Error(`Required WASM binary missing: ${v}`);
    const dest = path.join(STATIC_WASM, `wllama-${v}.wasm`);
    fs.copyFileSync(src, dest);
    const size = fs.statSync(dest).size;
    console.log(`  ✓ ${v}/wllama.wasm → wllama-${v}.wasm (${size} bytes)`);
  }
}

async function main() {
  console.log('Building report bundles...');
  await buildBundle('reports.ts', 'reports.bundle.js');
  await buildBundle('report-worker.ts', 'report-worker.bundle.js');
  console.log('Copying Wllama WASM binaries...');
  copyWasm();
  console.log('✓ Reports build complete.');
}

main().catch((err) => {
  console.error('Reports build failed:', err);
  process.exit(1);
});
