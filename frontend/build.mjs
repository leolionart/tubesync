// Bundles the components and font, copies Alpine, and packs the Material
// Symbols the page uses into one sprite. Everything is served by the app itself.
import { copyFileSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { build } from 'esbuild';

const here = (path) => new URL(path, import.meta.url);
const out = here('../web/dist/');
mkdirSync(out, { recursive: true });

await build({
  entryPoints: ['ui.js'], bundle: true, minify: true, format: 'iife', target: 'es2022',
  outfile: '../web/dist/ui.js', legalComments: 'eof', define: { 'process.env.NODE_ENV': '"production"' },
});
await build({
  entryPoints: ['fonts.css'], bundle: true, minify: true, outfile: '../web/dist/fonts.css',
  loader: { '.woff2': 'file' }, assetNames: 'fonts/[name]',
});
copyFileSync(here('node_modules/alpinejs/dist/cdn.min.js'), new URL('alpine.js', out));

const page = ['index.html', 'app.js'].map((name) => readFileSync(here(`../web/${name}`), 'utf8')).join('\n');
// icons are named as "i-<symbol name>" so the list is found in the sources
const names = [...new Set([...page.matchAll(/#i-([a-z][a-z0-9_]*)/g)].map((m) => m[1]))].sort();
const symbols = names.map((name) => {
  const svg = readFileSync(here(`node_modules/@material-symbols/svg-400/rounded/${name}-fill.svg`), 'utf8');
  const body = svg.slice(svg.indexOf('>') + 1, svg.lastIndexOf('</svg>'));
  return `<symbol id="i-${name}" viewBox="0 -960 960 960">${body}</symbol>`;
});
writeFileSync(new URL('icons.svg', out), `<svg xmlns="http://www.w3.org/2000/svg">${symbols.join('')}</svg>\n`);
console.log(`icons: ${names.join(', ')}`);
