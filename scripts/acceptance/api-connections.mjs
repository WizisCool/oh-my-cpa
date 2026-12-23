/** API Connections saves to CPA and opens saved connections through both URL forms. */
const connections = [
  { name: 'Acceptance Relay', baseURL: 'https://relay.acceptance.test/v1', key: 'acceptance-relay-key-0001' },
  { name: 'Acceptance Keyless Relay', baseURL: 'https://keyless.acceptance.test/v1' },
];

export async function runApiConnectionsAcceptance({ appURL, page, checkEventually }) {
  const connectionsPath = `${appURL}/api-connections`;
  const list = page.locator('.api-connections-page');
  const drawer = page.getByRole('dialog');
  const connectionName = drawer.getByRole('textbox', { name: /^(显示名称|Display Name)$/ });

  await page.goto(connectionsPath, { waitUntil: 'domcontentloaded' });
  let keyedConnectionId;
  for (const { name, baseURL, key } of connections) {
    const kind = key ? 'keyed' : 'keyless';
    await list.getByRole('button', { name: /^(添加接入|Add API Connection)$/ }).first().click();
    await drawer.getByRole('combobox', { name: /协议类型|Protocol/ }).waitFor({ state: 'visible' });
    await connectionName.fill(name);
    await drawer.getByRole('textbox', { name: /接入端点 Base URL|Endpoint Base URL/ }).fill(baseURL);
    if (key) {
      await drawer.getByPlaceholder(/api key|API 密钥/i).first().fill(key);
    }
    await drawer.getByRole('button', { name: /^(保存|Save)$/ }).click();
    await checkEventually(`CPA readback contains the new ${kind} connection`, async () => {
      const response = await page.request.get(`${appURL}/api/v1/management/providers`);
      if (!response.ok()) return false;
      const { providers } = await response.json();
      const saved = providers?.find((entry) => entry.name === name && entry.base_url === baseURL
        && entry.family === 'openai-compatibility' && entry.key_configured === Boolean(key));
      if (key) keyedConnectionId = saved?.id;
      return Boolean(saved?.id);
    }, { timeoutMs: 15_000 });
    await checkEventually(`the API Connections list shows the ${kind} connection`,
      () => list.getByText(name, { exact: true }).first().isVisible(), { timeoutMs: 15_000 });
  }

  const queryAndHash = `?provider=${encodeURIComponent(keyedConnectionId)}&source=acceptance%20route#details`;
  const canonicalURL = new URL(connectionsPath);
  for (const [entry, path] of [['canonical', connectionsPath], ['legacy', `${appURL}/ai-providers`]]) {
    await page.goto(`${path}${queryAndHash}`, { waitUntil: 'domcontentloaded' });
    await checkEventually(`${entry} deep link keeps the query and hash on the canonical URL`, async () => {
      const current = new URL(page.url());
      if (current.origin !== canonicalURL.origin || current.pathname !== canonicalURL.pathname) return false;
      if (current.hash !== '#details' || current.searchParams.get('source') !== 'acceptance route') return false;
      if (current.searchParams.has('provider')) {
        return page.url() === `${connectionsPath}${queryAndHash}`;
      }
      // Once ApiConnectionsPage loads fast enough to consume the one-shot
      // `provider` query parameter before this poll samples `page.url()`,
      // require the addressed drawer to be visible so a dropped param still fails.
      return connectionName.isVisible();
    });
    await checkEventually(`${entry} deep link opens the same connection drawer`,
      async () => await connectionName.isVisible() && (await connectionName.inputValue()) === connections[0].name);
    if (await drawer.isVisible()) {
      await drawer.getByRole('button', { name: /^(取消|Cancel)$/ }).click();
      await drawer.waitFor({ state: 'hidden' });
    }
  }

  // Multi-key OpenAI Chat Completions -> OpenAI Responses stays ONE grouped connection,
  // and adding another key to that Responses connection keeps it as ONE connection.
  const groupedName = 'Acceptance Multi-Key Responses';
  const groupedBaseURL = 'https://responses-grouped.acceptance.test/v1';
  await page.goto(connectionsPath, { waitUntil: 'domcontentloaded' });
  await list.getByRole('button', { name: /^(添加接入|Add API Connection)$/ }).first().click();
  await drawer.getByRole('combobox', { name: /协议类型|Protocol/ }).waitFor({ state: 'visible' });
  await connectionName.fill(groupedName);
  await drawer.getByRole('textbox', { name: /接入端点 Base URL|Endpoint Base URL/ }).fill(groupedBaseURL);
  await drawer.getByPlaceholder(/api key|API 密钥/i).first().fill('acceptance-multi-key-1');
  await drawer.getByRole('button', { name: /^(添加密钥条目|Add Key Entry)$/ }).click();
  await drawer.getByPlaceholder(/api key|API 密钥/i).nth(1).fill('acceptance-multi-key-2');
  await drawer.getByRole('button', { name: /^(保存|Save)$/ }).click();
  await drawer.waitFor({ state: 'hidden' });

  let groupedCompatId;
  await checkEventually('two-key OpenAI Compatible connection is saved', async () => {
    const response = await page.request.get(`${appURL}/api/v1/management/providers?connection=true`);
    if (!response.ok()) return false;
    const { providers } = await response.json();
    const saved = providers?.find((entry) => entry.name === groupedName && entry.family === 'openai-compatibility');
    groupedCompatId = saved?.id;
    return Boolean(saved && (saved.auth_indexes?.length ?? 0) === 2);
  }, { timeoutMs: 15_000 });

  // Open the saved 2-key connection and switch protocol to OpenAI Responses.
  await page.goto(`${connectionsPath}?provider=${encodeURIComponent(groupedCompatId)}`, { waitUntil: 'domcontentloaded' });
  await connectionName.waitFor({ state: 'visible' });
  const familySelect = drawer.getByRole('combobox', { name: /协议类型|Protocol/ });
  await familySelect.click();
  await page.getByRole('option', { name: /OpenAI Responses/i }).click();
  await drawer.getByRole('button', { name: /^(保存|Save)$/ }).click();
  await drawer.waitFor({ state: 'hidden' });

  let groupedCodexId;
  await checkEventually('switching 2-key OpenAI Compatible to Codex keeps ONE connection with 2 keys', async () => {
    const response = await page.request.get(`${appURL}/api/v1/management/providers?connection=true`);
    if (!response.ok()) return false;
    const { providers } = await response.json();
    const matches = (providers ?? []).filter((entry) => entry.base_url === groupedBaseURL && entry.family === 'codex');
    groupedCodexId = matches[0]?.id;
    return matches.length === 1 && (matches[0].connection_member_ids?.length ?? 0) === 2;
  }, { timeoutMs: 15_000 });

  // Re-open the Codex connection and add a 3rd key: it must remain ONE connection with 3 keys.
  await page.goto(`${connectionsPath}?provider=${encodeURIComponent(groupedCodexId)}`, { waitUntil: 'domcontentloaded' });
  await connectionName.waitFor({ state: 'visible' });
  await drawer.getByRole('button', { name: /^(添加密钥条目|Add Key Entry)$/ }).click();
  await drawer.getByPlaceholder(/api key|API 密钥/i).last().fill('acceptance-multi-key-3');
  await drawer.getByRole('button', { name: /^(保存|Save)$/ }).click();
  await drawer.waitFor({ state: 'hidden' });

  await checkEventually('adding a 3rd key to Codex keeps ONE connection with 3 keys', async () => {
    const response = await page.request.get(`${appURL}/api/v1/management/providers?connection=true`);
    if (!response.ok()) return false;
    const { providers } = await response.json();
    const matches = (providers ?? []).filter((entry) => entry.base_url === groupedBaseURL && entry.family === 'codex');
    return matches.length === 1 && (matches[0].connection_member_ids?.length ?? 0) === 3;
  }, { timeoutMs: 15_000 });
}
