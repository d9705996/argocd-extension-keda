const fs = require('node:fs');
const path = require('node:path');

const root = path.resolve(__dirname, '..');
const rules = {
  'README.md': [
    [/^(For release )v[0-9A-Za-z.-]+( \(the links work after it is published\):)$/gm, 1, true],
    [/(https:\/\/github\.com\/d9705996\/argocd-extension-keda\/\/deploy\?ref=)v[0-9A-Za-z.-]+(?=["\s]|$)/g, 1, true],
  ],
  'deploy/argocd-values.yaml': [
    [/(https:\/\/github\.com\/d9705996\/argocd-extension-keda\/\/deploy\?ref=)v[0-9A-Za-z.-]+(?=["\s]|$)/g, 1, true],
    [/(https:\/\/github\.com\/d9705996\/argocd-extension-keda\/releases\/download\/)v[0-9A-Za-z.-]+(?=\/(?:extension-keda\.tar|checksums\.txt))/g, 2, true],
  ],
  'deploy/backend.yaml': [
    [/(image: ghcr\.io\/d9705996\/argocd-extension-keda\/backend:)v[0-9A-Za-z.-]+$/gm, 1, true],
  ],
  'deploy/kustomization.yaml': [
    [/(https:\/\/github\.com\/d9705996\/argocd-extension-keda\/\/deploy\?ref=)v[0-9A-Za-z.-]+(?=["\s]|$)/g, 1, true],
    [/^(    newTag: )v[0-9A-Za-z.-]+$/gm, 1, true],
  ],
  'ui/package.json': [[/^(  "version": ")[^"]+(",$)/gm, 1, false]],
  'ui/package-lock.json': [
    [/^(  "version": ")[^"]+(",$)/gm, 1, false],
    [/(    "": \{\n      "name": "[^"]+",\n      "version": ")[^"]+(",$)/gm, 1, false],
  ],
};

function validateVersion(version) {
  const match = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$/.exec(version);
  if (!match || version.length > 128 ||
      (match[4] && match[4].split('.').some(part => /^\d+$/.test(part) && part.length > 1 && part.startsWith('0')))) {
    throw new Error('Expected a Docker-compatible semantic version such as v1.2.3 or v1.2.3-rc.1');
  }
}

function transform(file, content, version) {
  validateVersion(version);
  for (const [pattern, expected, tagged] of rules[file]) {
    let count = 0;
    content = content.replace(pattern, (_, prefix, suffix) => {
      count++;
      return prefix + (tagged ? version : version.slice(1)) +
        (typeof suffix === 'string' ? suffix : '');
    });
    if (count !== expected) {
      throw new Error(`${file}: expected ${expected} version reference(s), found ${count}`);
    }
  }
  return content;
}

function run(mode, version) {
  if (!['check', 'update'].includes(mode)) throw new Error('Usage: node hack/release-version.js <check|update> [vX.Y.Z]');
  if (!version && mode === 'check') {
    version = `v${JSON.parse(fs.readFileSync(path.join(root, 'ui/package.json'), 'utf8')).version}`;
  }
  validateVersion(version || '');
  const files = Object.keys(rules).map(file => {
    const name = path.join(root, file);
    const original = fs.readFileSync(name, 'utf8');
    return { file, name, original, updated: transform(file, original, version) };
  });
  const changed = files.filter(file => file.original !== file.updated);
  if (mode === 'check' && changed.length) {
    throw new Error(`Version ${version} does not match: ${changed.map(file => file.file).join(', ')}`);
  }
  if (mode === 'update') {
    for (const file of changed) fs.writeFileSync(file.name, file.updated);
  }
  console.log(`${mode === 'check' ? 'Verified' : 'Prepared'} ${version}`);
}

if (require.main === module) {
  try {
    run(process.argv[2], process.argv[3]);
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}

module.exports = { rules, transform, validateVersion };
