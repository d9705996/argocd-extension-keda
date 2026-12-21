const assert = require('node:assert/strict');
const { spawnSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const test = require('node:test');
const { rules, transform, validateVersion } = require('./release-version');

test('updates and verifies every release version reference', () => {
  const current = `v${JSON.parse(fs.readFileSync(path.join(__dirname, '../ui/package.json'), 'utf8')).version}`;
  const version = current === 'v1.2.3-rc.1' ? 'v1.2.4-rc.1' : 'v1.2.3-rc.1';
  for (const file of Object.keys(rules)) {
    const original = fs.readFileSync(path.join(__dirname, '..', file), 'utf8');
    const updated = transform(file, original, version);
    assert.notEqual(updated, original, file);
    assert.equal(transform(file, updated, version), updated, file);
    assert.notEqual(transform(file, updated, 'v1.2.3'), updated, file);
  }
});

test('rejects malformed, non-semver, and Docker-incompatible tags', () => {
  for (const version of ['1.2.3', 'v01.2.3', 'v1.2.3-01', 'v1.2.3+build', 'v1.2.3-',
    `v1.2.3-${'a'.repeat(122)}`]) {
    assert.throws(() => validateVersion(version), version);
  }
  for (const version of ['v0.1.0', 'v1.2.3-rc.1', 'v1.2.3-0']) {
    assert.doesNotThrow(() => validateVersion(version), version);
  }
});

test('fails rather than silently skipping a missing release reference', () => {
  assert.throws(() => transform('deploy/backend.yaml', 'image: missing\n', 'v1.2.3'),
    /expected 1 version reference/);
  assert.throws(() => transform('deploy/backend.yaml',
    'image: ghcr.io/d9705996/argocd-extension-keda/backend:v1.2.3+invalid\n', 'v1.2.3'),
  /expected 1 version reference/);
});

test('prepares a consistent release in an isolated checkout', t => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'keda-release-test-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  for (const file of [...Object.keys(rules), 'hack/release-version.js']) {
    const target = path.join(dir, file);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.copyFileSync(path.join(__dirname, '..', file), target);
  }
  const run = (...args) => spawnSync(process.execPath, [path.join(dir, 'hack/release-version.js'), ...args],
    { encoding: 'utf8' });
  const current = JSON.parse(fs.readFileSync(path.join(dir, 'ui/package.json'), 'utf8')).version;
  const version = current === '3.4.5-rc.2' ? 'v3.4.6-rc.2' : 'v3.4.5-rc.2';
  assert.notEqual(run('check', version).status, 0);
  assert.equal(run('update', version).status, 0);
  assert.equal(run('check', version).status, 0);
  const pkg = JSON.parse(fs.readFileSync(path.join(dir, 'ui/package.json'), 'utf8'));
  const lock = JSON.parse(fs.readFileSync(path.join(dir, 'ui/package-lock.json'), 'utf8'));
  assert.equal(pkg.version, version.slice(1));
  assert.equal(lock.version, pkg.version);
  assert.equal(lock.packages[''].version, pkg.version);
});
