import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { assertReleaseIdentity } from './release-identity.mjs';
import { createReleasePlan, compareReleaseTags } from './release-plan.mjs';
import {
  MANIFEST_NAME, SIGNATURE_NAME, createManifest, derivePublicKey, generateSigningKey, signManifest, verifyManifest, writeSignedManifest,
} from './sign-release-manifest.mjs';

const IDENTITY_REVISION = 'a'.repeat(40);
const IDENTITY_INPUT = { tag: 'v0.1.3', revision: IDENTITY_REVISION, repository: 'owner/repo', head: IDENTITY_REVISION };
const PLAN_INPUT = { tag: 'v0.1.0', packageVersion: '0.1.0', webVersion: '0.1.0', image: 'wiziscool/oh-my-cpa' };
const MANIFEST_RELEASE = { tag: 'v1.2.3', image: 'wiziscool/oh-my-cpa', digest: `sha256:${'ab'.repeat(32)}` };

test('lightweight and annotated tag resolution binds checkout and publication', () => {
  assertReleaseIdentity({ ...IDENTITY_INPUT, resolve: () => ({ object: { type: 'commit', sha: IDENTITY_REVISION } }) });
  const calls = [];
  assertReleaseIdentity({
    ...IDENTITY_INPUT,
    resolve: (endpoint) => {
      calls.push(endpoint);
      return { object: calls.length === 1 ? { type: 'tag', sha: 'b'.repeat(40) } : { type: 'commit', sha: IDENTITY_REVISION } };
    },
  });
  assert.equal(calls.length, 2);
  assert.throws(() => assertReleaseIdentity({ ...IDENTITY_INPUT, head: 'b'.repeat(40), resolve: () => assert.fail('must not resolve') }));
  assert.throws(() => assertReleaseIdentity({ ...IDENTITY_INPUT, resolve: () => ({ object: { type: 'commit', sha: 'b'.repeat(40) } }) }));
  assert.throws(() => assertReleaseIdentity({ ...IDENTITY_INPUT, resolve: () => ({ object: { type: 'tag', sha: IDENTITY_REVISION } }) }));
  assert.throws(() => assertReleaseIdentity({ ...IDENTITY_INPUT, tag: 'v1.0.0\nother', resolve: () => assert.fail() }));
});

test('first stable release names the image and both version aliases, then latest', () => {
  assert.deepEqual(
    createReleasePlan(PLAN_INPUT).tags,
    ['wiziscool/oh-my-cpa:v0.1.0', 'wiziscool/oh-my-cpa:0.1.0', 'wiziscool/oh-my-cpa:latest'],
  );
});

test('backports cannot move latest backwards, regardless of publication order', () => {
  const plan = createReleasePlan({
    ...PLAN_INPUT,
    releases: [{ tag_name: 'v0.2.0' }, { tag_name: 'v0.0.9' }, { tag_name: 'v9.0.0', prerelease: true }],
  });
  assert.equal(plan.isLatest, false);
  assert.equal(plan.tags.length, 2);
  assert.equal(compareReleaseTags('v0.10.0', 'v0.9.99'), 1);
  assert.equal(createReleasePlan({ ...PLAN_INPUT, releases: [{ tag_name: 'v9.0.0', draft: true }] }).isLatest, true);
});

test('malformed or mismatched release identities never reach Docker or GitHub', () => {
  for (const tag of ['v0.1.0-rc.1', 'v0.1.0+meta', 'v01.1.0', '0.1.0', 'v1.2', 'v0.1.0\nother=value']) {
    assert.throws(() => createReleasePlan({ ...PLAN_INPUT, tag }));
  }
  assert.throws(() => createReleasePlan({ ...PLAN_INPUT, packageVersion: '0.2.0' }));
  assert.throws(() => createReleasePlan({ ...PLAN_INPUT, webVersion: '0.2.0' }));
  for (const image of ['WizisCool/omc', 'docker.io/wiziscool/omc', 'wiziscool/omc:latest', 'wiziscool/omc\nkey=bad']) {
    assert.throws(() => createReleasePlan({ ...PLAN_INPUT, image }));
  }
});

test('a manifest verifies only as signed and only for its own key', () => {
  const { privateKey, publicKey } = generateSigningKey();
  assert.equal(derivePublicKey(privateKey), publicKey);
  const manifest = createManifest(MANIFEST_RELEASE);
  const signature = signManifest(manifest, privateKey);
  assert.ok(verifyManifest(manifest, signature, publicKey));
  assert.ok(!verifyManifest(manifest.replace('v1.2.3', 'v9.9.9'), signature, publicKey));
  assert.ok(!verifyManifest(manifest, signature, generateSigningKey().publicKey));
  assert.ok(!verifyManifest(manifest, signature, ''), 'An installation without a release key trusts nothing');
});

test('a manifest names one stable release and one image digest', () => {
  assert.deepEqual(JSON.parse(createManifest(MANIFEST_RELEASE)), {
    schema: 1,
    version: 'v1.2.3',
    image: { repository: 'wiziscool/oh-my-cpa', digest: MANIFEST_RELEASE.digest },
  });
  assert.throws(() => createManifest({ ...MANIFEST_RELEASE, tag: 'v1.2.3-rc1' }));
  assert.throws(() => createManifest({ ...MANIFEST_RELEASE, digest: 'latest' }));
  assert.throws(() => createManifest({ ...MANIFEST_RELEASE, image: ' ' }));
});

test('publication stops when the signing secret is absent or is not the trusted key', () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'omc-manifest-'));
  try {
    const { privateKey, publicKey } = generateSigningKey();
    const environment = {
      RELEASE_TAG: MANIFEST_RELEASE.tag,
      RELEASE_IMAGE: MANIFEST_RELEASE.image,
      RELEASE_DIGEST: MANIFEST_RELEASE.digest,
      RELEASE_SIGNING_KEY: privateKey,
    };
    assert.throws(() => writeSignedManifest(directory, { ...environment, RELEASE_SIGNING_KEY: '' }, publicKey), /RELEASE_SIGNING_KEY is not set/);
    assert.throws(() => writeSignedManifest(directory, environment, generateSigningKey().publicKey), /does not match/);
    assert.throws(() => writeSignedManifest(directory, environment, ''), /does not match/);
    assert.deepEqual(fs.readdirSync(directory), [], 'A refused manifest leaves nothing to upload');

    writeSignedManifest(directory, environment, publicKey);
    const manifest = fs.readFileSync(path.join(directory, MANIFEST_NAME), 'utf8');
    const signature = fs.readFileSync(path.join(directory, SIGNATURE_NAME), 'utf8');
    assert.ok(verifyManifest(manifest, signature.trim(), publicKey));
  } finally {
    fs.rmSync(directory, { recursive: true, force: true });
  }
});
