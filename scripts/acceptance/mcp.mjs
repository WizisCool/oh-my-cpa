import { FAKE_CPA_MANAGEMENT_KEY } from '../dev/fake-cpa.mjs';

/**
 * An external agent connects to the built console over MCP (Streamable HTTP under the
 * mount path) with the management key, sees the compact consolidated capability catalogue,
 * profiles, resources, and prompts, and reads through to the gateway; a console session
 * cookie is not an MCP credential.
 */
const INITIALIZE = { jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'acceptance', version: '1' } } };

export async function runMcpAcceptance({ appURL, page, check }) {
  const endpoint = `${appURL}/api/mcp`;
  const call = async (message, authorization = `Bearer ${FAKE_CPA_MANAGEMENT_KEY}`, query = '', contentType = 'application/json') => {
    const response = await fetch(`${endpoint}${query}`, {
      method: 'POST',
      headers: { 'Content-Type': contentType, Accept: 'application/json, text/event-stream', Authorization: authorization },
      body: JSON.stringify(message),
      signal: AbortSignal.timeout(15_000),
    });
    const text = await response.text();
    let body;
    try { body = JSON.parse(text); } catch { body = undefined; }
    return { status: response.status, body, text };
  };

  const initialized = await call(INITIALIZE, `Bearer ${FAKE_CPA_MANAGEMENT_KEY}`, '', 'application/json; charset=utf-8');
  check('an MCP client initializes with the management key (including charset=utf-8)', initialized.status === 200 && initialized.body?.result?.serverInfo?.name === 'oh-my-cpa',
    `status=${initialized.status} ${initialized.text.slice(0, 200)}`);

  const listed = await call({ jsonrpc: '2.0', id: 2, method: 'tools/list', params: {} });
  const names = (listed.body?.result?.tools ?? []).map((tool) => tool.name);
  const catalogueBytes = Buffer.byteLength(listed.text, 'utf8');
  check('the MCP catalogue offers the consolidated console capabilities within compact byte budget',
    names.includes('inventory_read') && names.includes('usage_analyze') && names.includes('omc_operation_status') && catalogueBytes < 32_768,
    `status=${listed.status} tools=${names.length} bytes=${catalogueBytes}`);

  const readonlyListed = await call({ jsonrpc: '2.0', id: 21, method: 'tools/list', params: {} }, `Bearer ${FAKE_CPA_MANAGEMENT_KEY}`, '?profile=readonly');
  const roNames = (readonlyListed.body?.result?.tools ?? []).map((tool) => tool.name).sort();
  const expectedReadonly = ['inventory_read', 'omc_overview', 'pricing_inspect', 'quota_analyze', 'requests_inspect', 'routing_inspect', 'usage_analyze'];
  check('the readonly MCP profile exposes only the exact seven read tools and omits approval polling',
    readonlyListed.status === 200 && JSON.stringify(roNames) === JSON.stringify(expectedReadonly),
    `status=${readonlyListed.status} tools=${roNames.join(',')}`);

  const resources = await call({ jsonrpc: '2.0', id: 22, method: 'resources/list', params: {} });
  const prompts = await call({ jsonrpc: '2.0', id: 23, method: 'prompts/list', params: {} });
  check('the MCP server exposes resources and operational prompts',
    (resources.body?.result?.resources?.length ?? 0) >= 5 && (prompts.body?.result?.prompts?.length ?? 0) >= 5,
    `resources=${resources.body?.result?.resources?.length ?? 0} prompts=${prompts.body?.result?.prompts?.length ?? 0}`);

  const read = await call({ jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'inventory_read', arguments: { resource: 'client_keys' } } });
  const readText = read.body?.result?.content?.[0]?.text ?? '';
  check('an MCP read reaches the gateway and succeeds', read.status === 200 && !read.body?.result?.isError && readText.includes('"status":"success"'),
    `status=${read.status} ${readText.slice(0, 200)}`);
  check('an MCP read does not return the management key', !read.text.includes(FAKE_CPA_MANAGEMENT_KEY));

  const withCookie = await page.request.post(endpoint, {
    headers: { 'Content-Type': 'application/json', Accept: 'application/json, text/event-stream' },
    data: INITIALIZE,
  });
  check('a console session cookie is refused as an MCP credential', withCookie.status() === 401, `status=${withCookie.status()}`);
  const wrongKey = await call(INITIALIZE, 'Bearer acceptance-wrong-key');
  check('a wrong bearer key is refused', wrongKey.status === 401, `status=${wrongKey.status}`);
}
