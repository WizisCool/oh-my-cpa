// Writes and signs the release manifest the updater verifies before it replaces the
// console. The manifest names the container image digest and the native release
// archives a release was published as; the signature is what lets an installation
// refuse an image or executable the maintainers did not build, even when the release's
// tag or attachments were replaced.
//
//   node scripts/release/sign-release-manifest.mjs <output directory>
//     reads RELEASE_TAG, RELEASE_IMAGE, RELEASE_DIGEST and RELEASE_SIGNING_KEY
//     (and optional RELEASE_REQUIRE_NATIVE=true to require all native archives)
//   node scripts/release/sign-release-manifest.mjs --generate-key <private key file>
//     one-time setup: see docs/dev/releasing.md
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { createHash, createPrivateKey, createPublicKey, generateKeyPairSync, sign, verify } from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { RELEASE_TARGETS } from './native-release.mjs';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
// Embedded into the Go binary, so the key a release is signed for and the key an
// installation trusts are one file.
export const PUBLIC_KEY_FILE = path.join(ROOT, 'internal/updater/release_public_key.txt');
export const MANIFEST_NAME = 'release-manifest.json';
export const SIGNATURE_NAME = 'release-manifest.json.sig';
const ED25519_KEY_BYTES = 32;
const SHA256_DIGEST_PATTERN = /^sha256:[0-9a-f]{64}$/;
const TARGET_KEY_PATTERN = /^(darwin|windows|linux|freebsd)\/(amd64|arm64)$/;

function loadPrivateKey(encoded) {
  assert.ok(encoded?.trim(), 'RELEASE_SIGNING_KEY is not set');
  const key = createPrivateKey({ key: Buffer.from(encoded.trim(), 'base64'), format: 'der', type: 'pkcs8' });
  assert.equal(key.asymmetricKeyType, 'ed25519', 'The release signing key must be an ed25519 key');
  return key;
}

/** The raw public half, base64, in the form the Go verifier reads. */
export function derivePublicKey(privateKey) {
  const der = createPublicKey(loadPrivateKey(privateKey)).export({ format: 'der', type: 'spki' });
  return der.subarray(der.length - ED25519_KEY_BYTES).toString('base64');
}

export function generateSigningKey() {
  const { privateKey } = generateKeyPairSync('ed25519');
  const encoded = privateKey.export({ format: 'der', type: 'pkcs8' }).toString('base64');
  return { privateKey: encoded, publicKey: derivePublicKey(encoded) };
}

function normalizeNativeAssets(native) {
  if (native === undefined) return undefined;
  assert.ok(native && typeof native === 'object' && !Array.isArray(native), 'native assets must be an object');
  const entries = Object.keys(native).sort();
  assert.ok(entries.length > 0, 'native assets must not be empty');
  const normalized = {};
  for (const key of entries) {
    assert.match(key, TARGET_KEY_PATTERN, `Unsupported native manifest target: ${key}`);
    const entry = native[key];
    assert.ok(entry && typeof entry === 'object' && !Array.isArray(entry), `Invalid native asset entry for ${key}`);
    const asset = typeof entry.asset === 'string' ? entry.asset.trim() : '';
    const binary = typeof entry.binary === 'string' ? entry.binary.trim() : '';
    assert.ok(asset && !asset.includes('/') && !asset.includes('\\') && asset !== '.' && asset !== '..',
      `Invalid native asset name for ${key}`);
    assert.ok(binary && !binary.includes('/') && !binary.includes('\\') && binary !== '.' && binary !== '..',
      `Invalid native binary name for ${key}`);
    assert.match(entry.sha256 ?? '', SHA256_DIGEST_PATTERN, `Invalid native sha256 digest for ${key}`);
    assert.ok(Number.isSafeInteger(entry.size) && entry.size > 0, `Invalid native archive size for ${key}`);
    normalized[key] = { asset, sha256: entry.sha256, size: entry.size, binary };
  }
  return normalized;
}

/**
 * Collects the SHA-256 digest and byte size of every packaged native release archive
 * in `directory` for `tag`. Fails closed if any expected target is missing, empty or
 * not a regular file.
 */
export function collectNativeAssets(directory, tag) {
  assert.match(tag ?? '', /^v\d+\.\d+\.\d+$/, 'RELEASE_TAG must be a stable vMAJOR.MINOR.PATCH tag');
  const version = tag.slice(1);
  const native = {};
  for (const { goos, goarch } of RELEASE_TARGETS) {
    const binary = goos === 'windows' ? 'oh-my-cpa.exe' : 'oh-my-cpa';
    const asset = `oh-my-cpa_${version}_${goos}_${goarch}.${goos === 'windows' ? 'zip' : 'tar.gz'}`;
    const fullPath = path.join(directory, asset);
    assert.ok(fs.existsSync(fullPath), `Missing native archive for signing: ${asset}`);
    const stat = fs.lstatSync(fullPath);
    assert.ok(stat.isFile(), `Native archive must be a regular file: ${asset}`);
    assert.ok(stat.size > 0, `Native archive must not be empty: ${asset}`);
    const digest = createHash('sha256').update(fs.readFileSync(fullPath)).digest('hex');
    native[`${goos}/${goarch}`] = {
      asset,
      sha256: `sha256:${digest}`,
      size: stat.size,
      binary,
    };
  }
  return normalizeNativeAssets(native);
}

export function createManifest({ tag, image, digest, native }) {
  assert.match(tag ?? '', /^v\d+\.\d+\.\d+$/, 'RELEASE_TAG must be a stable vMAJOR.MINOR.PATCH tag');
  assert.match(digest ?? '', SHA256_DIGEST_PATTERN, 'RELEASE_DIGEST must be a sha256 image digest');
  assert.ok(image?.trim(), 'RELEASE_IMAGE is not set');
  const payload = {
    schema: 1,
    version: tag,
    image: { repository: image.trim(), digest },
  };
  const normalizedNative = normalizeNativeAssets(native);
  if (normalizedNative !== undefined) {
    payload.native = normalizedNative;
  }
  // The signature covers these exact bytes; the verifier never re-serialises them.
  return `${JSON.stringify(payload, null, 2)}\n`;
}

export function signManifest(manifest, privateKey) {
  return sign(null, Buffer.from(manifest), loadPrivateKey(privateKey)).toString('base64');
}

export function verifyManifest(manifest, signature, publicKey) {
  const raw = Buffer.from(publicKey.trim(), 'base64');
  if (raw.length !== ED25519_KEY_BYTES) return false;
  // The fixed SPKI prefix of an ed25519 public key, so the raw key can be imported.
  const der = Buffer.concat([Buffer.from('302a300506032b6570032100', 'hex'), raw]);
  return verify(null, Buffer.from(manifest), createPublicKey({ key: der, format: 'der', type: 'spki' }), Buffer.from(signature, 'base64'));
}

export function writeSignedManifest(directory, environment, trustedPublicKey) {
  const entries = fs.existsSync(directory) ? fs.readdirSync(directory) : [];
  const hasNativeFiles = entries.some(name => name === 'checksums.txt' || /^oh-my-cpa_.*\.(tar\.gz|zip)$/.test(name));
  const requireNative = environment.RELEASE_REQUIRE_NATIVE === 'true' || hasNativeFiles;
  const native = requireNative ? collectNativeAssets(directory, environment.RELEASE_TAG) : undefined;
  const manifest = createManifest({
    tag: environment.RELEASE_TAG,
    image: environment.RELEASE_IMAGE,
    digest: environment.RELEASE_DIGEST,
    native,
  });
  const signature = signManifest(manifest, environment.RELEASE_SIGNING_KEY);
  // A release signed by a key no installation trusts would publish an update nobody
  // can apply, so the mismatch stops publication instead of surfacing in the field.
  assert.ok(verifyManifest(manifest, signature, trustedPublicKey),
    'RELEASE_SIGNING_KEY does not match internal/updater/release_public_key.txt');
  fs.writeFileSync(path.join(directory, MANIFEST_NAME), manifest);
  fs.writeFileSync(path.join(directory, SIGNATURE_NAME), `${signature}\n`);
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [first, second] = process.argv.slice(2);
  if (first === '--generate-key') {
    assert.ok(second, 'Usage: sign-release-manifest.mjs --generate-key <private key file>');
    const { privateKey, publicKey } = generateSigningKey();
    fs.writeFileSync(second, `${privateKey}\n`, { mode: 0o600, flag: 'wx' });
    fs.writeFileSync(PUBLIC_KEY_FILE, `${publicKey}\n`);
    console.log(`Private key written to ${second}; store it as the RELEASE_SIGNING_KEY secret, then delete the file.`);
    console.log(`Public key written to ${path.relative(ROOT, PUBLIC_KEY_FILE)}; commit it.`);
  } else {
    assert.ok(first, 'Usage: sign-release-manifest.mjs <output directory>');
    writeSignedManifest(first, process.env, fs.readFileSync(PUBLIC_KEY_FILE, 'utf8'));
    console.log(`Signed ${MANIFEST_NAME} for ${process.env.RELEASE_TAG}`);
  }
}
