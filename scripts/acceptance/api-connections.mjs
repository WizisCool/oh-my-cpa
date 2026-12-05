/** API Connections saves to CPA and opens saved connections through both URL forms. */
const connections = [
  { name: 'Acceptance Relay', baseURL: 'https://relay.acceptance.test/v1', key: 'acceptance-relay-key-0001' },
  { name: 'Acceptance Keyless Relay', baseURL: 'https://keyless.acceptance.test/v1' },
];

export async function runApiConnectionsAcceptance({ appURL, page, checkEventually }) {
  const connectionsPath = `${appURL}/api-connections`;
  const list = page.locator('.api-connections-page');
  const drawer = page.getByRole('dialog');
  const connectionName = drawer.getByPlaceholder(/DeepSeek 官方主线路|DeepSeek Official/);

  await page.goto(connectionsPath, { waitUntil: 'domcontentloaded' });
  let keyedConnectionId;
  for (const { name, baseURL, key } of connections) {
    const kind = key ? 'keyed' : 'keyless';
    await list.getByRole('button', { name: /^(添加接入|Add API Connection)$/ }).first().click();
    await drawer.getByRole('combobox', { name: /驱动类型 \/ 协议|Driver \/ Protocol/ }).waitFor({ state: 'visible' });
    await connectionName.fill(name);
    await drawer.getByPlaceholder(/api\.deepseek\.com\/v1/).fill(baseURL);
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
  for (const [entry, path] of [['canonical', connectionsPath], ['legacy', `${appURL}/ai-providers`]]) {
    await page.goto(`${path}${queryAndHash}`, { waitUntil: 'domcontentloaded' });
    await checkEventually(`${entry} deep link keeps the query and hash on the canonical URL`,
      () => page.url() === `${connectionsPath}${queryAndHash}`);
    await checkEventually(`${entry} deep link opens the same connection drawer`,
      async () => await connectionName.isVisible() && (await connectionName.inputValue()) === connections[0].name);
    if (await drawer.isVisible()) {
      await drawer.getByRole('button', { name: /^(取消|Cancel)$/ }).click();
      await drawer.waitFor({ state: 'hidden' });
    }
  }

  // The browser edits one connection while CPA's runtime still has three keys.
  await list.getByRole('button', { name: /^(编辑|Edit): Acceptance Relay$/ }).click();
  await connectionName.waitFor();
  const addKey = drawer.getByRole('button', { name: /添加密钥条目|Add Key Entry/ });
  const keyInputs = drawer.getByPlaceholder(/api key|API 密钥/i);
  await addKey.click();
  await keyInputs.last().fill('acceptance-relay-key-0002');
  await drawer.getByRole('combobox', { name: /驱动类型 \/ 协议|Driver \/ Protocol/ }).click();
  await page.getByRole('option', { name: /^Codex \(Response\)/ }).click();
  const saveConnection = async (id, expectedKeys) => {
    const result = page.waitForResponse((response) => response.request().method() === 'PUT'
      && new URL(response.url()).pathname.endsWith(`/management/providers/${id}`));
    await drawer.getByRole('button', { name: /^(保存|Save)$/ }).click();
    const response = await result;
    const { family, keys } = response.request().postDataJSON();
    const count = keys.filter(({ api_key }) => api_key?.trim()).length;
    if (family !== 'codex' || count !== expectedKeys) {
      throw new Error(`Expected ${expectedKeys} Responses keys from the editor, got ${count} for ${family}`);
    }
    const { code, id: savedId } = await response.json();
    if (!response.ok()) throw new Error(`Saving the Responses connection returned ${response.status()} (${code ?? 'no code'})`);
    return savedId;
  };
  const migratedID = await saveConnection(keyedConnectionId, 2);
  const readGrouped = async (count) => {
    const response = await page.request.get(`${appURL}/api/v1/management/providers?connection=true&include_keys=true`);
    if (!response.ok()) return undefined;
    const { providers } = await response.json();
    const matching = providers?.filter((entry) => entry.name === connections[0].name);
    if (matching?.length !== 1 || matching[0].id !== migratedID || matching[0].family !== 'codex' || matching[0].key_entries?.length !== count) return undefined;
    return matching[0];
  };
  let migrated;
  await checkEventually('the two keys move to one Responses connection', async () => Boolean(migrated = await readGrouped(2)));
  if (!migrated) return;
  await page.goto(`${connectionsPath}?provider=${encodeURIComponent(migrated.id)}`, { waitUntil: 'domcontentloaded' });
  await connectionName.waitFor();
  await addKey.click();
  await keyInputs.last().fill('acceptance-relay-key-0003');
  await saveConnection(migrated.id, 3);
  await checkEventually('adding a key retains one Responses connection after readback', async () => Boolean(await readGrouped(3)));
}
