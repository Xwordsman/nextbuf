import { readFile, readdir, writeFile } from 'node:fs/promises';
import { build } from 'esbuild';

const outputPath = 'static/rich-editor.js';
const result = await build({
  entryPoints: ['rich-editor.js'],
  outfile: outputPath,
  bundle: true,
  minify: true,
  format: 'esm',
  legalComments: 'eof',
  metafile: true,
  write: false,
});

const packages = new Set();
for (const input of Object.keys(result.metafile.outputs[outputPath].inputs)) {
  const match = input.match(/^(.*node_modules\/(?:@[^/]+\/)?[^/]+)\//);
  if (match) packages.add(match[1]);
}

const licenses = new Map();
for (const directory of [...packages].sort()) {
  const files = (await readdir(directory)).filter(name => /^(license|copying|notice)(\..+)?$/i.test(name));
  if (!files.length) throw new Error(`Missing license for ${directory}`);
  for (const file of files.sort()) {
    const license = (await readFile(`${directory}/${file}`, 'utf8')).trim().replaceAll('\r\n', '\n');
    const names = licenses.get(license) ?? [];
    names.push(directory.replace(/^.*node_modules\//, ''));
    licenses.set(license, names);
  }
}

const notices = [...licenses].map(([license, names]) => `${names.join(', ')}\n${license}`).join('\n\n');
await writeFile(outputPath, `${result.outputFiles[0].text}\n/*!\n${notices.replaceAll('*/', '* /')}\n*/\n`);
