import { test } from 'vitest';
import assert from 'node:assert/strict';
import { indexCredentialFiles, resolveProviderInfo } from '../../src/shared/types/usageEventIdentity.ts';
import { targetIdentity } from '../../src/features/dashboard/components/routing/routingIdentity.ts';
import type { UsageEvent } from '../../src/shared/types/usageEvents.ts';

test('a file-backed plugin API-key credential resolves its own profile without claiming OAuth', () => {
  // CPA v8.1.25+ labels a plugin credential's requests `apikey` while still reporting
  // the auth file's runtime index. The file is then the only evidence of which connection
  // answered: no configured provider claims the index and the credential reports no account.
  const pluginTitles = new Map([['zai', 'Z.ai']]);
  const pluginLogos = { zai: 'https://cdn.example.test/zai.svg' };
  const pluginFile = { name: 'zai-operator.json', auth_index: 'auth-zai', provider: 'zai', type: 'apikey' };
  const credentials = indexCredentialFiles([pluginFile]);
  const event = {
    id: 20,
    provider: 'zai',
    auth_type: 'apikey',
    auth_index: 'auth-zai',
    tokens: { total: 10, input: 5, output: 5, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0 },
  } as UsageEvent;

  const resolved = resolveProviderInfo(event, credentials, {}, [], pluginLogos, false, pluginTitles);
  assert.equal(resolved.isOAuth, false, 'an API-key file never claims an OAuth sign-in');
  assert.equal(resolved.title, 'Z.ai', 'the plugin title names the provider the file belongs to');
  assert.equal(resolved.credential, 'zai-operator.json', 'the file itself is the credential line');
  assert.equal(resolved.authFile, 'zai-operator.json');
  assert.equal(resolved.logo, pluginLogos.zai, 'the plugin logo marks the credential');
  assert.ok(resolved.iconId, 'the cell still resolves a brand mark');
  assert.equal(resolved.accountIdentity, undefined, 'a plugin API-key file reports no account');

  // A credential the operator named prints that name on its line, exactly as the OAuth half does.
  const named = resolveProviderInfo(
    { ...event, auth_index: 'auth-zai-named' },
    indexCredentialFiles([{ ...pluginFile, auth_index: 'auth-zai-named', display_name: 'Team seat' }]),
    {},
    [],
    pluginLogos,
    false,
    pluginTitles,
  );
  assert.equal(named.credential, 'Team seat');

  // A file that records only its credential type still resolves through its provider key.
  const typeOnly = resolveProviderInfo(
    { ...event, auth_index: 'auth-zai-type' },
    indexCredentialFiles([{ name: 'zai-type.json', auth_index: 'auth-zai-type', type: 'zai' }]),
    {},
    [],
    pluginLogos,
    false,
    pluginTitles,
  );
  assert.equal(typeOnly.isOAuth, false);
  assert.equal(typeOnly.title, 'Z.ai');
  assert.equal(typeOnly.credential, 'zai-type.json');

  // The dashboard's routing target and the request row read the same resolution.
  assert.equal(
    targetIdentity(event, { credentials, providerIcons: {}, pluginLogos, pluginTitles }).credential,
    'zai-operator.json',
    'a file-backed API-key credential is named by its file instead of the bare index',
  );

  // A configured API-key provider is still named by the operator's configuration, and its
  // key line still comes from the record's own server-side mask.
  const configured = resolveProviderInfo(
    { ...event, provider: 'openai-compatible-relay', auth_index: 'relay-key' },
    credentials,
    {},
    [{ id: 'relay-0', name: 'Relay', upstream_name: 'relay', family: 'openai-compatibility', auth_indexes: ['relay-key'] }],
    pluginLogos,
    false,
    pluginTitles,
  );
  assert.equal(configured.isOAuth, false);
  assert.equal(configured.title, 'Relay');
  assert.equal(configured.credential, undefined, 'a configured provider keeps its credential on the record');

  // A true OAuth credential keeps its sign-in badge, account line and plugin artwork.
  const oauth = resolveProviderInfo(
    { ...event, auth_type: 'oauth' },
    indexCredentialFiles([{ name: 'zai-seat.json', auth_index: 'auth-zai', provider: 'zai', type: 'zai', email: 'user@example.com' }]),
    {},
    [],
    pluginLogos,
    false,
    pluginTitles,
  );
  assert.equal(oauth.isOAuth, true);
  assert.equal(oauth.title, 'Z.ai');
  assert.equal(oauth.credential, 'us•••r@example.com');
  assert.equal(oauth.accountIdentity, 'user@example.com');
  assert.equal(oauth.logo, pluginLogos.zai);

  // A catalog that has not been read yet leaves the same name unproven, so the row keeps
  // warning that a configured provider can still replace it.
  const unproven = resolveProviderInfo(event, credentials, {}, [], pluginLogos, true, pluginTitles);
  assert.equal(unproven.title, 'Z.ai', 'the file still names the cell while the read is outstanding');
  assert.equal(unproven.isIdentityUnknown, true, 'an unread catalog leaves the file-derived name unconfirmed');
  assert.equal(resolved.isIdentityUnknown, false, 'a read catalog confirms the same name');

  // Two configured providers publishing the index conflict, and a conflict is never guessed:
  // neither the file nor either provider names the cell.
  const ambiguous = resolveProviderInfo(
    event,
    credentials,
    {},
    [
      { id: 'zai-a', name: 'Z.ai Team', auth_indexes: ['auth-zai'] },
      { id: 'zai-b', name: 'Z.ai Personal', auth_indexes: ['auth-zai'] },
    ],
    pluginLogos,
    false,
    pluginTitles,
  );
  assert.equal(ambiguous.title, 'zai', 'an ambiguous index keeps the recorded label');
  assert.equal(ambiguous.credential, undefined, 'an ambiguous index borrows no credential from the file');

  // A live file is better evidence than the archive for the same index, so it outranks it.
  const liveOverArchive = resolveProviderInfo(
    event,
    credentials,
    {},
    [],
    pluginLogos,
    false,
    pluginTitles,
    undefined,
    {
      archivedCredentials: new Map([
        ['auth-zai', { auth_index: 'auth-zai', kind: 'apikey', provider_name: 'Retired relay', key_mask: 'sk-ret••••••••ired' }],
      ]),
    },
  );
  assert.equal(liveOverArchive.title, 'Z.ai', 'the live file names the cell over an archived entry');
  assert.equal(liveOverArchive.credential, 'zai-operator.json');

  // When an older record's resource_name differs from the live file sharing the same index,
  // resolveCredential withholds the live file's display_name; the row must keep that guard.
  const reusedIndex = resolveProviderInfo(
    { ...event, resource_name: 'history.json' },
    indexCredentialFiles([{ name: 'new.json', display_name: 'New seat', auth_index: 'auth-zai', provider: 'zai', type: 'apikey' }]),
    {},
    [],
    pluginLogos,
    false,
    pluginTitles,
  );
  assert.equal(reusedIndex.credential, 'history.json', 'a mismatched resource_name does not adopt the new file display_name');
});
