import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { Textarea } from '@/shared/components/ui/textarea';
import { DeleteOutlined, PlusOutlined } from '../../../shared/components/icons';
import type { useT } from '../../../shared/i18n';
import { Notice } from '../../../shared/components/feedback';
import type { ConfigFieldDefinition } from '../../../shared/types/configSchema';

// The placeholder the safe YAML carries for a stored secret, mirrored from
// UnchangedSentinel in internal/cpa/configyaml/configyaml.go. It round-trips
// untouched for a kept secret; the server restores the stored value.
export const ICE_UNCHANGED_SENTINEL = '__OMCPA_UNCHANGED__';

const ICE_URL_SCHEMES = ['stun', 'stuns', 'turn', 'turns'];

export interface IceServerWireValue {
  urls: string[];
  username?: string;
  credential?: string;
}

type IceSecretMode = 'keep' | 'set' | 'clear' | 'absent' | 'undecided';

interface IceServerRow {
  key: string;
  urlsText: string;
  hasStoredUsername: boolean;
  hasStoredCredential: boolean;
  usernameMode: IceSecretMode;
  usernameValue: string;
  credentialMode: IceSecretMode;
  credentialValue: string;
}

let nextRowKey = 1;

function parseUrls(text: string): string[] {
  return text.split('\n').map((line) => line.trim()).filter((line) => line !== '');
}

function invalidUrl(text: string): string | null {
  for (const line of parseUrls(text)) {
    const scheme = line.split(':')[0]?.toLowerCase() ?? '';
    if (!ICE_URL_SCHEMES.includes(scheme)) return line;
  }
  return null;
}

function rowsFromWire(list: unknown): IceServerRow[] {
  const items = Array.isArray(list) ? list : [];
  return items.map((item) => rowFromWire({
    urls: Array.isArray((item as IceServerWireValue)?.urls) ? (item as IceServerWireValue).urls : [],
    username: (item as IceServerWireValue)?.username,
    credential: (item as IceServerWireValue)?.credential,
  }));
}

function rowFromWire(value: IceServerWireValue): IceServerRow {
  const usernameKept = value.username === ICE_UNCHANGED_SENTINEL;
  const credentialKept = value.credential === ICE_UNCHANGED_SENTINEL;
  return {
    key: `ice_${nextRowKey++}`,
    urlsText: (value.urls ?? []).join('\n'),
    hasStoredUsername: usernameKept,
    hasStoredCredential: credentialKept,
    usernameMode: usernameKept ? 'keep' : value.username != null && value.username !== '' ? 'set' : 'absent',
    usernameValue: usernameKept || value.username == null ? '' : value.username,
    credentialMode: credentialKept ? 'keep' : value.credential != null && value.credential !== '' ? 'set' : 'absent',
    credentialValue: credentialKept || value.credential == null ? '' : value.credential,
  };
}

function rowToWire(row: IceServerRow): IceServerWireValue {
  const wire: IceServerWireValue = { urls: parseUrls(row.urlsText) };
  // An empty replacement retains the stored secret via the sentinel. The
  // server refuses restoration if the server identities changed, rather than
  // pairing the secret with another server or silently clearing it.
  if (row.usernameMode === 'keep' || row.usernameMode === 'undecided') {
    wire.username = ICE_UNCHANGED_SENTINEL;
  } else if (row.usernameMode === 'set') {
    wire.username = row.usernameValue;
  } else if (row.usernameMode === 'clear') {
    wire.username = '';
  }
  if (row.credentialMode === 'keep' || row.credentialMode === 'undecided') {
    wire.credential = ICE_UNCHANGED_SENTINEL;
  } else if (row.credentialMode === 'set') {
    wire.credential = row.credentialValue;
  } else if (row.credentialMode === 'clear') {
    wire.credential = '';
  }
  return wire;
}

interface IceServersEditorProps {
  field: ConfigFieldDefinition;
  value: unknown;
  disabled?: boolean;
  ariaDescribedBy?: string;
  t: ReturnType<typeof useT>;
  onChange: (field: ConfigFieldDefinition, value: unknown) => void;
}

/**
 * The codex live-media-relay ICE server list. Each server names its STUN/TURN
 * URLs in the clear and carries TURN secrets the browser never sees, so every
 * secret has an explicit state: keep the stored value, replace it, clear it,
 * or leave the server without one.
 *
 * The server restores kept secrets by position, which is why the list offers
 * no reorder: any change to the servers' identities or order turns remaining
 * keeps into explicit re-entry decisions, and a save that still carries a
 * sentinel for a moved entry is refused rather than mispaired.
 */
export const IceServersEditor: React.FC<IceServersEditorProps> = ({
  field,
  value,
  disabled,
  ariaDescribedBy,
  t,
  onChange,
}) => {
  // Rows live in local state rather than deriving from the value prop on every
  // render: keep and undecided share a sentinel on the wire, but only one
  // displays a replacement input. Own echoes must not erase that distinction.
  // An external change (discard, or an edit in the source view) resyncs; the
  // editor's own emits echo back identically and are ignored.
  const [rows, setRows] = React.useState<IceServerRow[]>(() => rowsFromWire(value));
  const lastWireRef = React.useRef<unknown>(rows.map(rowToWire));
  // The server identities the operator was shown: a kept secret stays valid
  // only while the list still names the same servers in order.
  const snapshotRef = React.useRef<string[]>(rows.map((row) => row.urlsText));
  if (JSON.stringify(value ?? null) !== JSON.stringify(lastWireRef.current)) {
    const next = rowsFromWire(value);
    setRows(next);
    // Remember what was received, not what it normalized to: key order or
    // dropped empty fields would otherwise keep the comparison unequal and
    // resync on every render. Own emits echo back identically either way.
    lastWireRef.current = value;
    snapshotRef.current = next.map((row) => row.urlsText);
  }
  const snapshot = snapshotRef.current;
  const shapeChanged = rows.length !== snapshot.length
    || rows.some((row, index) => row.urlsText !== snapshot[index]);

  const emit = React.useCallback((next: IceServerRow[]) => {
    const wire = next.map(rowToWire);
    lastWireRef.current = wire;
    setRows(next);
    onChange(field, wire);
  }, [field, onChange]);

  const patchRow = React.useCallback((key: string, patch: Partial<IceServerRow>) => {
    const next = rows.map((row) => {
      if (row.key !== key) return row;
      const merged = { ...row, ...patch };
      // A server whose URLs no longer match what was shown cannot keep its
      // stored secrets: they become explicit re-entry decisions.
      if (patch.urlsText !== undefined && patch.urlsText !== snapshot[rows.indexOf(row)]) {
        if (merged.usernameMode === 'keep') merged.usernameMode = 'undecided';
        if (merged.credentialMode === 'keep') merged.credentialMode = 'undecided';
      }
      return merged;
    });
    // Adding, removing or rewording any server invalidates every other keep,
    // because the server pairs kept secrets with entries by position.
    const nextShapeChanged = next.length !== snapshot.length
      || next.some((row, index) => row.urlsText !== snapshot[index]);
    emit(nextShapeChanged
      ? next.map((row) => ({
        ...row,
        usernameMode: row.usernameMode === 'keep' ? 'undecided' as IceSecretMode : row.usernameMode,
        credentialMode: row.credentialMode === 'keep' ? 'undecided' as IceSecretMode : row.credentialMode,
      }))
      : next);
  }, [rows, snapshot, emit]);

  const addRow = React.useCallback(() => {
    emit([...rows, {
      key: `ice_${nextRowKey++}`,
      urlsText: '',
      hasStoredUsername: false,
      hasStoredCredential: false,
      usernameMode: 'absent',
      usernameValue: '',
      credentialMode: 'absent',
      credentialValue: '',
    }]);
  }, [rows, emit]);

  const removeRow = React.useCallback((key: string) => {
    const next = rows.filter((row) => row.key !== key);
    emit(next.map((row) => ({
      ...row,
      usernameMode: row.usernameMode === 'keep' ? 'undecided' as IceSecretMode : row.usernameMode,
      credentialMode: row.credentialMode === 'keep' ? 'undecided' as IceSecretMode : row.credentialMode,
    })));
  }, [rows, emit]);

  const setSecretMode = React.useCallback((key: string, secret: 'username' | 'credential', mode: IceSecretMode) => {
    patchRow(key, secret === 'username' ? { usernameMode: mode } : { credentialMode: mode });
  }, [patchRow]);

  const needsReentry = rows.some((row) => row.usernameMode === 'undecided' || row.credentialMode === 'undecided');

  const renderSecret = (row: IceServerRow, secret: 'username' | 'credential') => {
    const mode = secret === 'username' ? row.usernameMode : row.credentialMode;
    const secretValue = secret === 'username' ? row.usernameValue : row.credentialValue;
    const label = secret === 'username' ? t('cfg.ice_username') : t('cfg.ice_credential');
    const hasStoredSecret = secret === 'username' ? row.hasStoredUsername : row.hasStoredCredential;
    const startReplacement = () => patchRow(row.key, secret === 'username'
      ? { usernameMode: hasStoredSecret ? 'undecided' : 'set', usernameValue: '' }
      : { credentialMode: hasStoredSecret ? 'undecided' : 'set', credentialValue: '' });
    const updateReplacement = (text: string) => {
      const nextMode: IceSecretMode = text !== '' ? 'set' : hasStoredSecret ? 'undecided' : 'absent';
      patchRow(row.key, secret === 'username'
        ? { usernameMode: nextMode, usernameValue: text }
        : { credentialMode: nextMode, credentialValue: text });
    };
    return (
      <div className="ice-server-secret">
        <div className="ice-server-label">{label}</div>
        {mode === 'keep' && (
          <div className="ice-server-secret-row">
            <Input className="ice-server-secret-input" value="••••••••" disabled aria-label={label} />
            <Button size="sm" disabled={disabled} onClick={startReplacement}>
              {t('cfg.ice_replace')}
            </Button>
            <Button size="sm" disabled={disabled} onClick={() => setSecretMode(row.key, secret, 'clear')}>
              {t('cfg.ice_clear')}
            </Button>
          </div>
        )}
        {mode === 'set' && (
          <div className="ice-server-secret-row">
            <Input
              className="ice-server-secret-input"
              value={secretValue}
              disabled={disabled}
              aria-label={label}
              placeholder={label}
              onChange={(event) => updateReplacement(event.target.value)}
            />
            <Button size="sm" disabled={disabled} onClick={() => setSecretMode(row.key, secret, 'clear')}>
              {t('cfg.ice_clear')}
            </Button>
          </div>
        )}
        {mode === 'clear' && (
          <div className="ice-server-secret-row">
            <span className="text-caption text-muted-foreground">{t('cfg.ice_will_clear')}</span>
            <Button size="sm" disabled={disabled} onClick={startReplacement}>
              {t('cfg.ice_replace')}
            </Button>
          </div>
        )}
        {mode === 'absent' && (
          <div className="ice-server-secret-row">
            <Button size="sm" disabled={disabled} onClick={startReplacement}>
              {t('cfg.ice_add_secret', { secret: label })}
            </Button>
          </div>
        )}
        {mode === 'undecided' && (
          <div className="ice-server-secret-row">
            <Input
              className="ice-server-secret-input"
              value={secretValue}
              disabled={disabled}
              aria-label={label}
              placeholder={t('cfg.ice_reenter_placeholder')}
              onChange={(event) => updateReplacement(event.target.value)}
            />
            <Button size="sm" disabled={disabled} onClick={() => setSecretMode(row.key, secret, 'clear')}>
              {t('cfg.ice_clear')}
            </Button>
          </div>
        )}
      </div>
    );
  };

  if (rows.length === 0) {
    return (
      <div className="ice-servers-editor">
        <Button
          aria-describedby={ariaDescribedBy}
          icon={<PlusOutlined />}
          disabled={disabled}
          onClick={addRow}
        >
          {t('cfg.ice_add_server')}
        </Button>
      </div>
    );
  }

  return (
    <div className="ice-servers-editor has-rows">
      {shapeChanged && (
        <Notice tone="warning" title={t('cfg.ice_reentry_notice')} />
      )}
      <div className="ice-servers-list">
        {rows.map((row, index) => {
          const badUrl = invalidUrl(row.urlsText);
          const emptyUrls = parseUrls(row.urlsText).length === 0;
          return (
            <div key={row.key} className="ice-server-card">
              <div className="ice-server-card-head">
                <span className="ice-server-card-title">{t('cfg.ice_server_title', { n: index + 1 })}</span>
                <Button
                  size="sm"
                  variant="ghost"
                  danger
                  icon={<DeleteOutlined />}
                  disabled={disabled}
                  aria-label={t('cfg.ice_remove_server', { n: index + 1 })}
                  onClick={() => removeRow(row.key)}
                />
              </div>
              <div className="ice-server-urls">
                <div className="ice-server-label">{t('cfg.ice_urls')}</div>
                <Textarea
                  id={index === 0 ? `cfg-${field.id}` : undefined}
                  aria-describedby={index === 0 ? ariaDescribedBy : undefined}
                  className="config-mono-textarea"
                  value={row.urlsText}
                  disabled={disabled}
                  autoSize={{ minRows: 1, maxRows: 4 }}
                  placeholder={t('cfg.ice_urls_placeholder')}
                  aria-label={t('cfg.ice_urls')}
                  onChange={(event) => patchRow(row.key, { urlsText: event.target.value })}
                />
                {emptyUrls && <div className="setting-note is-error">{t('cfg.ice_urls_required')}</div>}
                {badUrl && <div className="setting-note is-error">{t('cfg.ice_bad_url', { url: badUrl })}</div>}
              </div>
              <div className="ice-server-secrets">
                {renderSecret(row, 'username')}
                {renderSecret(row, 'credential')}
              </div>
            </div>
          );
        })}
      </div>
      <div className="ice-servers-footer">
        <Button size="sm" variant="dashed" icon={<PlusOutlined />} disabled={disabled} onClick={addRow}>
          {t('cfg.ice_add_server')}
        </Button>
      </div>
      {shapeChanged && needsReentry && (
        <div className="text-caption text-muted-foreground">{t('cfg.ice_reentry_hint')}</div>
      )}
    </div>
  );
};
