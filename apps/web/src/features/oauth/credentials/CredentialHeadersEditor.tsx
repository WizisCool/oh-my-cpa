import { useRef } from 'react';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { SecretInput } from '@/shared/components/common/SecretInput';
import { SectionHeading } from '@/shared/components/common/SectionHeading';
import { ToolButton } from '@/shared/components/common/ToolButton';
import { DeleteOutlined, PlusOutlined } from '@/shared/components/icons';
import { useT } from '@/shared/i18n';
import styles from './AuthFileDetailDrawer.module.css';

const MAX_HEADER_CHANGES = 64;

export interface CredentialHeader {
  id: string;
  name: string;
  value: string;
  isStored: boolean;
}

export function readCredentialHeaders(names: string[] = []): CredentialHeader[] {
  return names.map((name) => ({ id: `stored-${name}`, name, value: '', isStored: true }));
}

// CPA merges by exact name. A blank replacement keeps a saved value private;
// only deleting the row sends the empty string that removes it.
export function credentialHeaderPatch(rows: CredentialHeader[], baseline: CredentialHeader[]) {
  // Saved names are read-only. CPA can already have two spellings of the same HTTP header.
  const names = new Set(rows.filter((row) => row.isStored).map((row) => row.name.toLowerCase()));
  const changes = new Map(baseline.map(({ name }) => [name, '']));
  for (const row of rows) {
    if (row.isStored && row.value === '') {
      changes.delete(row.name);
      continue;
    }
    const name = row.name.trim();
    const value = row.value.trim();
    const key = name.toLowerCase();
    if (!/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(name) || (!row.isStored && names.has(key)) ||
        !value || /[\u0000-\u0008\u000a-\u001f\u007f]/.test(row.value)) {
      return { error: 'af.headers_invalid' } as const;
    }
    names.add(key);
    changes.set(name, value);
  }
  if (changes.size > MAX_HEADER_CHANGES) return { error: 'af.headers_limit' } as const;
  return { headers: changes.size ? Object.fromEntries(changes) : undefined };
}

interface Props {
  rows: CredentialHeader[];
  isDisabled: boolean;
  error?: string;
  onChange: (next: CredentialHeader[]) => void;
}

export function CredentialHeadersEditor({ rows, isDisabled, error, onChange }: Props) {
  const t = useT();
  const nextId = useRef(0);
  const update = (row: CredentialHeader, patch: Partial<CredentialHeader>) =>
    onChange(rows.map((item) => item === row ? { ...row, ...patch } : item));

  return (
    <>
      <SectionHeading
        title={t('pro.section_headers')}
        hint={t('af.headers_hint')}
        count={rows.length || undefined}
        extra={
          <Button size="sm" icon={<PlusOutlined />} disabled={isDisabled || rows.length >= MAX_HEADER_CHANGES}
            onClick={() => onChange([...rows, { id: `new-${nextId.current++}`, name: '', value: '', isStored: false }])}>
            {t('pro.add_header_entry')}
          </Button>
        }
      />
      {rows.map((row, index) => {
        const ValueInput = /auth|cookie|token|secret|key|password|credential/i.test(row.name) ? SecretInput : Input;
        return (
          <div key={row.id} className={styles['header-row']}>
            <Input
              monospace
              aria-label={`${t('af.header_name')} ${index + 1}`}
              placeholder={t('af.header_name')}
              autoComplete="off"
              autoCapitalize="off"
              spellCheck={false}
              value={row.name}
              maxLength={256}
              disabled={isDisabled}
              readOnly={row.isStored}
              onChange={(e) => update(row, { name: e.target.value })}
              dir='ltr'
              className='rtl-placeholder'
            />
            <ValueInput
              monospace
              autoComplete="off"
              autoCapitalize="off"
              spellCheck={false}
              aria-label={`${t('af.header_value')} ${index + 1}`}
              placeholder={t(row.isStored ? 'af.header_keep' : 'af.header_value')}
              value={row.value}
              maxLength={4096}
              disabled={isDisabled}
              onChange={(e) => update(row, { value: e.target.value })}
              dir='ltr'
              className='rtl-placeholder'
            />
            <ToolButton variant="ghost" danger size="sm" icon={<DeleteOutlined />}
              label={`${t('common.delete')}: ${row.name || t('pro.section_headers')}`}
              disabled={isDisabled}
              onClick={() => onChange(rows.filter((item) => item !== row))}
            />
          </div>
        );
      })}
      {error && <p role="alert" className="text-danger">{error}</p>}
    </>
  );
}
