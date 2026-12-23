/**
 * How an external agent reaches this console over MCP, as text the operator copies.
 *
 * Pure, so the snippets can be asserted without a browser: a wrong flag or a mangled URL here is
 * a guide that reads fine and fails in someone's terminal.
 */

/** The environment variable every snippet reads the management key from, matching the stdio bridge. */
export const MANAGEMENT_KEY_VARIABLE = 'OMCPA_CPA_MANAGEMENT_KEY';

export const CONNECT_CLIENTS = ['claude', 'codex', 'gemini', 'cursor', 'paseo', 'json'] as const;
export type ConnectClient = typeof CONNECT_CLIENTS[number];

export const CONNECT_TRANSPORTS = ['http', 'stdio'] as const;
export type ConnectTransport = typeof CONNECT_TRANSPORTS[number];

/** The tool sets the endpoint serves, as `internal/mcpbridge` names them. */
export const CONNECT_PROFILES = ['standard', 'core', 'readonly'] as const;
export type ConnectProfile = typeof CONNECT_PROFILES[number];

/** What the stdio bridge is started from until the operator says where theirs is. */
export const DEFAULT_BINARY_PATH = '/path/to/oh-my-cpa';

/** The console address an agent is given: where this page was loaded from, base path included. */
export function consoleUrl(origin: string, basePath: string): string {
  return `${origin.replace(/\/+$/, '')}${basePath === '/' ? '' : basePath.replace(/\/+$/, '')}`;
}

export function mcpEndpoint(origin: string, basePath: string): string {
  return `${consoleUrl(origin, basePath)}/api/mcp`;
}

/**
 * Whether the management key would cross a network unencrypted. Loopback is exempt for the same
 * reason the stdio bridge accepts plain HTTP there: the traffic never leaves the machine.
 */
export function isInsecureOrigin(origin: string): boolean {
  let url: URL;
  try {
    url = new URL(origin);
  } catch {
    return false;
  }
  if (url.protocol !== 'http:') return false;
  const host = url.hostname.replace(/^\[|\]$/g, '');
  return !(host === 'localhost' || host === '::1' || /^127(\.\d{1,3}){3}$/.test(host));
}

/** The endpoint a client is given. The standard set is the default, so its address carries no query. */
export function profileEndpoint(origin: string, basePath: string, profile: ConnectProfile): string {
  return `${mcpEndpoint(origin, basePath)}${profile === 'standard' ? '' : `?profile=${profile}`}`;
}

/** Tool definitions are JSON, which tokenizers read at about four bytes a token. */
export function schemaTokens(bytes: number): number {
  return Math.round(bytes / 4);
}

export interface ConnectOptions {
  client: ConnectClient;
  transport: ConnectTransport;
  profile: ConnectProfile;
  origin: string;
  basePath: string;
  /** Where the `oh-my-cpa` binary is on the client's machine; only the stdio bridge needs it. */
  binaryPath: string;
  /** Fills the slot where a client accepts the key only as a literal. */
  keyPlaceholder: string;
}

export interface ConnectSnippet {
  /** The fence language the block is highlighted as. */
  lang: 'bash' | 'toml' | 'json';
  code: string;
  /** The file it belongs in; absent for a command and for a client whose file is its own business. */
  location?: string;
  /** Whether the client reads the key from the environment, so none is written into a file. */
  isKeyFromEnvironment: boolean;
}

const SERVER_NAME = 'oh-my-cpa';

function shellQuoted(value: string): string {
  return /^[\w@%+=:,./~-]+$/.test(value) ? value : `'${value.split("'").join(`'\\''`)}'`;
}

/** A TOML basic string; JSON's escapes are a subset of TOML's. */
const tomlString = (value: string) => JSON.stringify(value);

function jsonServer(server: Record<string, unknown>): string {
  return JSON.stringify({ mcpServers: { [SERVER_NAME]: server } }, null, 2);
}

/**
 * One client's configuration.
 *
 * Where the client can read the key from the environment, the snippet names the variable rather
 * than leaving a slot for the key itself, so the secret is not pasted into a file or a shell
 * history. Each client expands variables in its own syntax, and one that documents none gets a
 * placeholder to replace.
 */
export function connectSnippet({ client, transport, profile, origin, basePath, binaryPath, keyPlaceholder }: ConnectOptions): ConnectSnippet {
  const endpoint = profileEndpoint(origin, basePath, profile);
  const command = binaryPath.trim() || DEFAULT_BINARY_PATH;
  const isHTTP = transport === 'http';
  // The bridge's own settings; the key joins them in each client's syntax.
  const environment: Record<string, string> = {
    OMCPA_SERVER_URL: consoleUrl(origin, basePath),
    ...(profile === 'standard' ? {} : { OMCPA_MCP_PROFILE: profile }),
  };
  const bridge = (key: string) => ({ command, args: ['mcp'], env: { ...environment, [MANAGEMENT_KEY_VARIABLE]: key } });
  const headers = (key: string) => ({ Authorization: `Bearer ${key}` });
  const literal = `<${keyPlaceholder}>`;

  switch (client) {
    case 'claude': {
      // Single-quote the `${...}` reference so the shell passes it literally to Claude Code rather
      // than expanding the secret into `~/.claude.json`; Claude expands `${VAR}` at runtime.
      // An option has to stand between `--env`, which takes any number of values, and the server's name.
      const lines = isHTTP
        ? [`claude mcp add --transport http ${SERVER_NAME} "${endpoint}"`, `--header 'Authorization: Bearer \${${MANAGEMENT_KEY_VARIABLE}}'`]
        : [
          'claude mcp add',
          ...Object.entries(environment).map(([name, value]) => `--env ${name}=${shellQuoted(value)}`),
          `--env '${MANAGEMENT_KEY_VARIABLE}=\${${MANAGEMENT_KEY_VARIABLE}}'`,
          `--transport stdio ${SERVER_NAME} -- ${shellQuoted(command)} mcp`,
        ];
      return { lang: 'bash', code: lines.join(' \\\n  '), isKeyFromEnvironment: true };
    }
    case 'codex': {
      const lines = isHTTP
        ? [`url = ${tomlString(endpoint)}`, `bearer_token_env_var = ${tomlString(MANAGEMENT_KEY_VARIABLE)}`]
        : [
          `command = ${tomlString(command)}`,
          'args = ["mcp"]',
          `env = { ${Object.entries(environment).map(([name, value]) => `${name} = ${tomlString(value)}`).join(', ')} }`,
          `env_vars = [${tomlString(MANAGEMENT_KEY_VARIABLE)}]`,
        ];
      return { lang: 'toml', code: [`[mcp_servers.${SERVER_NAME}]`, ...lines].join('\n'), location: '~/.codex/config.toml', isKeyFromEnvironment: true };
    }
    case 'gemini': {
      const key = `$${MANAGEMENT_KEY_VARIABLE}`;
      return {
        lang: 'json',
        code: jsonServer(isHTTP ? { httpUrl: endpoint, headers: headers(key) } : bridge(key)),
        location: '~/.gemini/settings.json',
        isKeyFromEnvironment: true,
      };
    }
    case 'cursor': {
      const key = `\${env:${MANAGEMENT_KEY_VARIABLE}}`;
      return {
        lang: 'json',
        code: jsonServer(isHTTP ? { url: endpoint, headers: headers(key) } : bridge(key)),
        location: '~/.cursor/mcp.json',
        isKeyFromEnvironment: true,
      };
    }
    case 'paseo':
      return {
        lang: 'json',
        code: jsonServer(isHTTP ? { type: 'http', url: endpoint, headers: headers(literal) } : { type: 'stdio', ...bridge(literal) }),
        isKeyFromEnvironment: false,
      };
    case 'json':
      return {
        lang: 'json',
        code: jsonServer(isHTTP ? { url: endpoint, headers: headers(literal) } : bridge(literal)),
        isKeyFromEnvironment: false,
      };
  }
}

/** Whether a path segment is shaped like an operation id, so a mistyped address is not sent to the server. */
export function isOperationID(value: string): boolean {
  return /^[0-9a-f]{48}$/.test(value);
}
