/**
 * Bundles the tracker and dashboard from TypeScript sources
 */

const fs = require('fs');
const path = require('path');

const STATIC_JS_DIR = path.join(__dirname, '..', 'static', 'js');

function removeFile(filePath) {
  try {
    fs.unlinkSync(filePath);
  } catch {
    // File doesn't exist, ignore
  }
}

async function build() {
  console.log('Minifying JavaScript files...\n');

  await require('esbuild').build({
    entryPoints: [path.join(__dirname, '../fe_src/analytics.ts')],
    bundle: true, format: 'iife', target: 'es2020', minify: true,
    outfile: path.join(STATIC_JS_DIR, 'analytics.min.js'), legalComments: 'eof',
    banner: { js: '/*! Includes web-vitals, Copyright Google LLC, Apache-2.0. License: /static/js/web-vitals.LICENSE.txt */' },
  });
  fs.copyFileSync(path.join(__dirname, '../node_modules/web-vitals/LICENSE'), path.join(STATIC_JS_DIR, 'web-vitals.LICENSE.txt'));
  removeFile(path.join(STATIC_JS_DIR, 'analytics.js'));
  removeFile(path.join(STATIC_JS_DIR, 'tracking-contract.json'));

  await require('esbuild').build({
    entryPoints: [path.join(__dirname, '../fe_src/dashboard.ts')],
    bundle: true, format: 'iife', target: 'es2020', minify: true,
    outfile: path.join(STATIC_JS_DIR, 'dashboard.min.js'), legalComments: 'linked',
  });

  const notices = path.join(STATIC_JS_DIR, 'dashboard.min.js.LEGAL.txt');
  if (fs.existsSync(notices)) fs.writeFileSync(notices, fs.readFileSync(notices, 'utf8').replace(/[ \t]+$/gm, ''));

  for (const [source, output] of [
    ['echarts/LICENSE', 'echarts.LICENSE.txt'],
    ['echarts/NOTICE', 'echarts.NOTICE.txt'],
    ['zrender/LICENSE', 'zrender.LICENSE.txt'],
  ]) fs.copyFileSync(path.join(__dirname, '../node_modules', source), path.join(STATIC_JS_DIR, output));

  const talkdomPath = path.join(STATIC_JS_DIR, 'talkdom.js');
  if (fs.existsSync(talkdomPath)) {
    const size = fs.statSync(talkdomPath).size;
    console.log(`  ✓ talkdom.js (${size} bytes)`);
  }

  console.log('\n✓ Minification complete!');
}

build().catch(error => {
  console.error('Minification failed:', error);
  process.exit(1);
});
