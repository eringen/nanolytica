const fs = require('node:fs');
const path = require('node:path');

const source = path.dirname(require.resolve('talkdom/package.json'));
const target = path.join(__dirname, '../static/js');
for (const [from, to] of [
  ['dist/talkdom.min.js', 'talkdom.js'],
  ['dist/talkdom.min.js.map', 'talkdom.min.js.map'],
  ['dist/talkdom-ws.min.js', 'talkdom-ws.min.js'],
  ['dist/talkdom-ws.min.js.map', 'talkdom-ws.min.js.map'],
  ['LICENSE', 'talkdom.LICENSE.txt'],
]) fs.copyFileSync(path.join(source, from), path.join(target, to));
console.log(`Copied talkDOM ${require('talkdom/package.json').version} core and WebSocket plugin`);
