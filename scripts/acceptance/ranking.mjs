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
  let pendingRequestId = null;
  let boundCredential = null;
  let avatarId = '1';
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

    if (request.method === 'GET' && url.pathname === '/v1/auth/github/start') {
      response.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      response.end('<!doctype html><title>OAuth OK</title><p>Authorized</p>');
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
          metric: board === 'ttft' ? '260.00' : board === 'usage' ? '15000000' : board === 'cache' ? '64.50' : '96.40',
          ...(board === 'overall' ? {
            details: {
              total_tokens: '15000000',
              request_count: '4200',
              success_rate: '99.80',
              cache_read_rate: '64.50',
              ttft_mean_ms: '260.00',
              latency_mean_ms: '1150.00',
            },
          } : {}),
        },
      ];
      if (registered && !withdrawn) {
        entries.push({
          rank: 2,
          client_id: clientId,
          display_name: displayName,
          avatar_id: avatarId,
          metric: board === 'ttft' ? '320.00' : board === 'usage' ? '920000' : board === 'cache' ? '48.20' : '91.20',
          ...(board === 'overall' ? {
            details: {
              total_tokens: '920000',
              request_count: '180',
              success_rate: '99.44',
              cache_read_rate: '48.20',
              ttft_mean_ms: '320.00',
              latency_mean_ms: '1380.00',
            },
          } : {}),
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
      if (body.avatar_id) avatarId = String(body.avatar_id);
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
      const created = !registered;
      registered = true;
      withdrawn = false;
      json(response, created ? 201 : 200, {
        client_id: clientId,
        display_name: displayName,
        avatar_id: avatarId,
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

  return { server, requests, reports };
}

export async function runRankingAcceptance({ appURL, page, check, checkEventually, fakeRanking, fakeRankingURL }) {
  const initial = await page.evaluate(async ({ base, target }) => {
    const cookieMatch = document.cookie.match(/(?:^|;\s*)omc_csrf=([^;]+)/);
    const csrf = cookieMatch ? decodeURIComponent(cookieMatch[1]) : '';
    const statusResp = await fetch(`${base}/api/v1/management/ranking/status`, { credentials: 'include' });
    const status = await statusResp.json();
    const putResp = await fetch(`${base}/api/v1/management/ranking/settings`, {
      method: 'PUT',
      credentials: 'include',
      headers: {
        'Content-Type': 'application/json',
        'X-Requested-With': 'XMLHttpRequest',
        ...(csrf ? { 'X-CSRF-Token': csrf } : {}),
      },
      body: JSON.stringify({
        service_url: target,
        config_revision: status.config_revision,
      }),
    });
    return { status: putResp.status };
  }, { base: appURL, target: fakeRankingURL });
  check('ranking service URL updates to controlled local fake server', initial.status === 200, `status=${initial.status}`);

  await page.goto(`${appURL}/ranking`, { waitUntil: 'domcontentloaded' });
  await page.getByTestId('ranking-page').waitFor({ state: 'visible', timeout: 15000 });
  await checkEventually('ranking leaderboard loads entries from controlled local service', async () =>
    (await page.getByTestId('ranking-page').innerText()).includes('AlphaGateway'),
  );

  // Switch board tab to TTFT and back to Overall.
  await page.getByTestId('ranking-board-tabs').getByText(/首字延迟|First-Token Latency/).click();
  await checkEventually('ranking switches to TTFT board cleanly', () =>
    fakeRanking.requests.some((req) => req.path === '/v1/leaderboards/ttft/today'),
  );
  await page.getByTestId('ranking-board-tabs').getByText(/综合总榜|Overall/).click();

  // Join via GitHub OAuth flow against controlled local server with explicit avatar choice.
  await page.getByTestId('ranking-join-btn').click();
  await page.getByTestId('ranking-join-modal').waitFor({ state: 'visible' });
  await page.getByTestId('ranking-avatar-opt-2').waitFor({ state: 'visible' });
  await page.getByTestId('ranking-avatar-opt-2').click();
  await page.getByTestId('ranking-start-oauth').click();
  await page.getByTestId('ranking-oauth-waiting').waitFor({ state: 'visible' });
  await page.getByTestId('ranking-check-oauth').click();
  await page.getByTestId('ranking-join-modal').waitFor({ state: 'hidden' });

  await checkEventually('completed OAuth registration binds seat and highlights self on leaderboard', async () => {
    const text = await page.getByTestId('ranking-page').innerText();
    return text.includes('E2E-Operator');
  });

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
