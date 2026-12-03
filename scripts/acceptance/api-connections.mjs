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
}
