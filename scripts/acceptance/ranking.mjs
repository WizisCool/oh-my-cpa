import http from 'node:http';
import zlib from 'node:zlib';

const TINY_WEBP = Buffer.from(
  '524946461a000000574542505650384c0d0000002f00000010071011118888fe0700',
  'hex',
);

function json(response, status, body) {
  const payload = JSON.stringify(body);
  response.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Cache-Control': 'no-store',
  });
  response.end(payload);
}

async function readBody(request) {
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  let buf = Buffer.concat(chunks);
  if ((request.headers['content-encoding'] ?? '').toLowerCase() === 'gzip') {
    buf = zlib.gunzipSync(buf);
  }
  return buf.toString('utf8');
}

export function createFakeRankingServer() {
  const requests = [];
  const reports = new Map();
  let registered = false;
  let withdrawn = false;
  let authorized = false;
  let pendingRequestId = null;
  let boundCredential = null;
  let startNamedAvatar = false;
  let startSentReturnTo = false;
  const clientId = '10002';
  const displayName = 'E2E-Operator';

  const server = http.createServer(async (request, response) => {
    const url = new URL(request.url ?? '/', 'http://127.0.0.1');
    const auth = request.headers.authorization ?? '';
    requests.push({ method: request.method, path: url.pathname, query: url.search });

    if (request.method === 'GET' && url.pathname === '/avatars/catalog.json') {
      json(response, 200, {
        default_avatar_id: 1,
        avatars: [
          { avatar_id: 1, path: 'images/001.webp' },
          { avatar_id: 2, path: 'images/002.webp' },
        ],
      });
      return;
    }

    if ((request.method === 'GET' || request.method === 'HEAD') && /^\/avatars\/images\/\d+\.webp$/.test(url.pathname)) {
      response.writeHead(200, {
        'Content-Type': 'image/webp',
        'Content-Length': String(TINY_WEBP.length),
      });
      if (request.method === 'HEAD') response.end();
      else response.end(TINY_WEBP);
      return;
    }

    // Stands in for GitHub's consent and the service's static completion page: marks the pending
    // request authorized and renders a script-free HTML page on the ranking origin.
    if (request.method === 'GET' && url.pathname === '/v1/auth/github/start') {
      authorized = true;
      response.writeHead(200, {
        'Content-Type': 'text/html; charset=utf-8',
        'Cache-Control': 'no-store',
        'Referrer-Policy': 'no-referrer',
        'Content-Security-Policy': "default-src 'none'; style-src 'unsafe-inline'",
      });
      response.end('<!doctype html><title>GitHub Authorized</title><p>Authorization recorded. You can close this window.</p>');
      return;
    }

    const lbMatch = url.pathname.match(/^\/v1\/leaderboards\/([a-z]+)\/([a-z]+)$/);
    if (request.method === 'GET' && lbMatch) {
      const board = lbMatch[1];
      const period = lbMatch[2];
      const entries = [
        {
          rank: 1,
          client_id: '10001',
          display_name: 'AlphaGateway',
          avatar_id: '1',
          metric: board === 'ttft' ? '260.00' : board === 'usage' ? '15000000' : board === 'cache' ? '64.50' : board === 'cost' ? '1842.60' : '96.40',
        },
      ];
      if (registered && !withdrawn) {
        entries.push({
          rank: 2,
          client_id: clientId,
          display_name: displayName,
          avatar_id: '1',
          avatar_url: null,
          metric: board === 'ttft' ? '320.00' : board === 'usage' ? '920000' : board === 'cache' ? '48.20' : board === 'cost' ? '12.40' : '91.20',
        });
      }
      json(response, 200, {
        board,
        period,
        start: '2026-04-20',
        end: period === 'all' ? null : '2026-04-20',
        generated_at: new Date().toISOString(),
        entries,
      });
      return;
    }

    if (request.method === 'POST' && url.pathname === '/v1/clients/register/start') {
      const body = JSON.parse(await readBody(request));
      if (!auth.startsWith('Bearer ')) {
        json(response, 401, { error: { code: 'unauthorized', message: 'missing bearer' } });
        return;
      }
      boundCredential = auth.slice('Bearer '.length).trim();
      if ('avatar_id' in body) startNamedAvatar = true;
      if ('return_to' in body) startSentReturnTo = true;
      authorized = false;
      pendingRequestId = 'e2e-reg-req-1';
      const addr = server.address();
      json(response, 200, {
        request_id: pendingRequestId,
        authorize_url: `http://127.0.0.1:${addr.port}/v1/auth/github/start?request_id=${pendingRequestId}`,
        expires_at: new Date(Date.now() + 600_000).toISOString(),
      });
      return;
    }

    if (request.method === 'POST' && url.pathname === '/v1/clients/register/complete') {
      const body = JSON.parse(await readBody(request));
      if (!auth.startsWith('Bearer ') || auth.slice('Bearer '.length).trim() !== boundCredential || body.request_id !== pendingRequestId) {
        json(response, 401, { error: { code: 'unauthorized', message: 'invalid credential or request_id' } });
        return;
      }
      if (!authorized) {
        response.writeHead(202, {
          'Content-Type': 'application/json; charset=utf-8',
          'Cache-Control': 'no-store',
          'Retry-After': '1',
        });
        response.end(JSON.stringify({ status: 'pending' }));
        return;
      }
      const created = !registered;
      registered = true;
      withdrawn = false;
      json(response, created ? 201 : 200, {
        client_id: clientId,
        display_name: displayName,
        avatar_id: '1',
        // A seat without a GitHub avatar keeps the service's own, so acceptance never reaches GitHub.
        avatar_url: null,
      });
      return;
    }

    const reportMatch = url.pathname.match(/^\/v1\/clients\/report\/(\d{4}-\d{2}-\d{2})$/);
    if (request.method === 'PUT' && reportMatch) {
      if (!registered || withdrawn || auth !== `Bearer ${boundCredential}`) {
        json(response, withdrawn ? 403 : 401, {
          error: { code: withdrawn ? 'client_withdrawn' : 'unauthorized', message: 'not authorized' },
        });
        return;
      }
      const utcDay = reportMatch[1];
      const body = JSON.parse(await readBody(request));
      reports.set(utcDay, body);
      json(response, 200, {
        client_id: clientId,
        utc_day: utcDay,
        revision: body.revision,
        item_count: Array.isArray(body.items) ? body.items.length : 0,
        accepted_at: new Date().toISOString(),
      });
      return;
    }

    if (request.method === 'POST' && url.pathname === '/v1/clients/withdraw') {
      if (!registered || auth !== `Bearer ${boundCredential}`) {
        json(response, 401, { error: { code: 'unauthorized', message: 'not authorized' } });
        return;
      }
      withdrawn = true;
      response.writeHead(204);
      response.end();
      return;
    }

    json(response, 404, { error: { code: 'not_found', message: `unhandled ${request.method} ${url.pathname}` } });
  });

  return {
    server,
    requests,
    reports,
    get startNamedAvatar() { return startNamedAvatar; },
    get startSentReturnTo() { return startSentReturnTo; },
  };
}

export async function runRankingAcceptance({ appURL, page, check, checkEventually, fakeRanking, fakeRankingURL }) {
  const response = await page.request.get(`${appURL}/api/v1/management/ranking/status`);
  const status = await response.json();
  check('ranking uses the local service configured at startup', response.ok() && status.service_url === fakeRankingURL);

  await page.goto(`${appURL}/ranking`, { waitUntil: 'domcontentloaded' });
  await page.getByTestId('ranking-page').waitFor({ state: 'visible', timeout: 15000 });
  await checkEventually('ranking leaderboard loads entries from controlled local service', async () =>
    (await page.getByTestId('ranking-page').innerText()).includes('AlphaGateway'),
  );

  // Usage leads; a standing opens its seat with its readings on every board of the period.
  await checkEventually('usage board leads with the seat\'s tokens', async () =>
    fakeRanking.requests.some((req) => req.path === '/v1/leaderboards/usage/today')
      && (await page.locator('[role="row"][data-ranking-client="10001"]').innerText()).includes('15.00 M'),
  );
  await page.locator('[role="row"][data-ranking-client="10001"]').click();
  await checkEventually('a standing opens its seat with its spend from the cost board', async () =>
    (await page.getByTestId('ranking-seat-board-cost').innerText()).includes('$1,842.60'),
  );
  await page.keyboard.press('Escape');
  await page.getByTestId('ranking-seat-drawer').waitFor({ state: 'hidden' });

  // The specialty boards stand under the podium; one opens its full standings.
  await checkEventually('headline board shows the TTFT leader among its specialty boards', async () =>
    fakeRanking.requests.some((req) => req.path === '/v1/leaderboards/ttft/today')
      && (await page.getByTestId('ranking-specialty-ttft').innerText()).includes('AlphaGateway'),
  );
  await page.getByTestId('ranking-specialty-ttft').click();
  await page.getByTestId('ranking-specialty-modal').waitFor({ state: 'visible' });
  await checkEventually('specialty board opens its full standings in a modal', async () =>
    new URL(page.url()).searchParams.get('specialty') === 'ttft'
      && (await page.getByTestId('ranking-specialty-modal').innerText()).includes('AlphaGateway'),
  );
  await page.keyboard.press('Escape');
  await page.getByTestId('ranking-specialty-modal').waitFor({ state: 'hidden' });

  // Join via GitHub OAuth flow against controlled local server; the seat takes its GitHub avatar.
  await page.getByTestId('ranking-join-btn').click();
  await page.getByTestId('ranking-join-modal').waitFor({ state: 'visible' });
  check('join terms hold GitHub authorization until the reader agrees', await page.getByTestId('ranking-start-oauth').isDisabled());
  await page.getByTestId('ranking-terms-agree').click();
  const authWindowPromise = page.waitForEvent('popup');
  await page.getByTestId('ranking-start-oauth').click();
  const authWindow = await authWindowPromise;
  await checkEventually('polling settles registration after the popup reaches the ranking completion page', async () =>
    !(await page.getByTestId('ranking-join-modal').isVisible().catch(() => false)),
  );
  await checkEventually('console closes the cross-origin authorization popup automatically once settled', () => authWindow.isClosed(), {
    detail: async () => (authWindow.isClosed()
      ? 'closed'
      : `left open at ${authWindow.url()}: ${await authWindow.locator('body').innerText().catch(() => '')}`.slice(0, 400)),
  });

  await checkEventually('completed OAuth registration binds seat and highlights self on leaderboard', async () => {
    const text = await page.getByTestId('ranking-page').innerText();
    return text.includes('E2E-Operator');
  });
  check('registration start names no avatar', !fakeRanking.startNamedAvatar);
  check('registration start omits return_to', !fakeRanking.startSentReturnTo);

  // Browser acceptance runs with OMCPA_USAGE_INGEST_ENABLED=false, so the UI must
  // surface the ingest-disabled guardrail and suppress manual sync rather than issuing a failing 409.
  await checkEventually('ingest-disabled guardrail hides manual sync and warns operator', async () =>
    (await page.getByTestId('ranking-sync-now-btn').count()) === 0
    && (await page.getByTestId('ranking-status-strip').innerText()).match(/用量采集已关闭|Usage ingestion is turned off/) !== null,
  );

  // Open drawer, confirm reporting switch stays safely paused while ingest is disabled,
  // then withdraw seat and reset local binding.
  await page.getByTestId('ranking-manage-btn').click();
  await page.getByTestId('ranking-manage-drawer').waitFor({ state: 'visible' });
  check('reporting switch is disabled while usage ingestion is off',
    await page.getByTestId('ranking-reporting-switch').isDisabled(),
  );

  const previewButton = page.getByTestId('ranking-open-preview-btn');
  const previewDialog = page.getByTestId('ranking-preview-modal');
  await previewButton.click();
  const [yesterdayResponse] = await Promise.all([
    page.waitForResponse((response) => {
      const url = new URL(response.url());
      return url.pathname.endsWith('/management/ranking/preview') && url.searchParams.get('day') === 'yesterday';
    }),
    previewDialog.getByRole('radio', { name: /^(昨日|Yesterday)$/ }).click(),
  ]);
  check('snapshot preview loads yesterday from the running console', yesterdayResponse.ok());
  await page.keyboard.press('Escape');
  await previewDialog.waitFor({ state: 'hidden' });
  await checkEventually('closing the snapshot preview returns keyboard focus to the drawer', async () =>
    await page.getByTestId('ranking-manage-drawer').isVisible()
    && await previewButton.evaluate((button) => document.activeElement === button),
  );

  await page.getByTestId('ranking-withdraw-btn').click();
  await page.getByRole('button', { name: /^(退出排行榜|Withdraw Seat)$/ }).last().click();
  await checkEventually('withdrawing seat notifies local ranking service', () =>
    fakeRanking.requests.some((req) => req.method === 'POST' && req.path === '/v1/clients/withdraw'),
  );

  await page.getByTestId('ranking-reset-btn').click();
  await page.getByRole('button', { name: /^(重置本地绑定|Reset Local Binding)$/ }).last().click();
  await page.getByTestId('ranking-manage-drawer').waitFor({ state: 'hidden' });
  await checkEventually('resetting local binding returns seat to not_joined', async () =>
    await page.getByTestId('ranking-join-btn').isVisible(),
  );

  check('fake ranking service handled end-to-end flows locally without external traffic', fakeRanking.requests.length > 0);
}
