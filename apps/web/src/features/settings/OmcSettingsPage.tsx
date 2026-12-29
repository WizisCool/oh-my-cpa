import React from 'react';
import { useLocation, useNavigate } from 'react-router-dom';
import { PageHeader } from '../../shared/components/common/PageHeader';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { useSectionEntrance, Workbench } from '../../shared/components/common/Workbench';
import {
  DatabaseOutlined,
  FormatPainterOutlined,
  GlobalOutlined,
  NodeIndexOutlined,
  UpgradeOutlined,
} from '../../shared/components/icons';
import { useT } from '../../shared/i18n';
import {
  OMC_SETTINGS_SECTIONS,
  omcSettingRowId,
  resolveOmcSettingsHash,
  type OmcSettingsSectionId,
} from '../../shared/types/omcSettings';
import { focusSettingControl, lightSettingRow } from '../../shared/utils/settingArrival';
import { AppearanceSettings } from './components/AppearanceSettings';
import { DataSettings } from './components/DataSettings';
import { LanguageSettings } from './components/LanguageSettings';
import { NetworkSettings } from './components/NetworkSettings';
import { UpdateSettings } from './components/UpdateSettings';

const SECTIONS: Record<OmcSettingsSectionId, { icon: React.ReactNode; Content: React.ComponentType }> = {
  appearance: { icon: <FormatPainterOutlined />, Content: AppearanceSettings },
  language: { icon: <GlobalOutlined />, Content: LanguageSettings },
  data: { icon: <DatabaseOutlined />, Content: DataSettings },
  updates: { icon: <UpgradeOutlined />, Content: UpdateSettings },
  network: { icon: <NodeIndexOutlined />, Content: NetworkSettings },
};

/**
 * The console's own settings, apart from CPA's configuration: what is chosen here is stored on the spot
 * for this deployment, where CPA's is a draft over a file that a revision guards.
 *
 * Everything on the page applies as it is chosen, so the page has no Save. A setting that is more than
 * one value keeps its line here and opens a dialog (`DialogSettingRow`).
 *
 * The address is the only record of which section is open (`resolveOmcSettingsHash`), so a section can be
 * linked, reloaded and returned to, and a setting's own address leads the reader to its row.
 */
export function OmcSettingsPage() {
  const t = useT();
  const navigate = useNavigate();
  const { hash, key: visit } = useLocation();
  const { sectionId, settingId } = resolveOmcSettingsHash(hash);
  const index = OMC_SETTINGS_SECTIONS.findIndex((section) => section.id === sectionId);
  const entrance = useSectionEntrance(index);
  const mainRef = React.useRef<HTMLDivElement>(null);
  const { Content } = SECTIONS[sectionId];

  const openSection = (id: OmcSettingsSectionId) => {
    mainRef.current?.closest('.app-content')?.scrollTo({ top: 0, behavior: 'instant' });
    if (id !== sectionId || settingId) void navigate({ hash: id }, { replace: true });
  };

  // `visit` makes a second trip to the same setting light it again. The frame's wait is for the control:
  // a picker decides which of its options takes the keyboard only once it has mounted. When a control is
  // still disabled while its query loads, focus falls back to the row and advances to the control as soon
  // as it enables, unless the user moves focus elsewhere or navigates away first.
  React.useEffect(() => {
    if (!settingId) return undefined;
    let observer: MutationObserver | undefined;
    let onFocusIn: ((event: FocusEvent) => void) | undefined;
    const stopWaiting = () => {
      observer?.disconnect();
      observer = undefined;
      if (onFocusIn) {
        document.removeEventListener('focusin', onFocusIn);
        onFocusIn = undefined;
      }
    };
    const frame = requestAnimationFrame(() => {
      const row = document.getElementById(omcSettingRowId(settingId));
      if (!row) return;
      row.scrollIntoView({ block: 'center', behavior: 'instant' });
      lightSettingRow(row);
      if (focusSettingControl(row)) return;
      row.tabIndex = -1;
      row.focus({ preventScroll: true });
      if (typeof MutationObserver === 'undefined') return;
      onFocusIn = (event) => {
        if (!(event.target instanceof Node) || !row.contains(event.target)) stopWaiting();
      };
      document.addEventListener('focusin', onFocusIn);
      observer = new MutationObserver(() => {
        if (document.activeElement !== row && document.activeElement !== document.body && document.activeElement !== null) {
          stopWaiting();
          return;
        }
        if (focusSettingControl(row)) stopWaiting();
      });
      observer.observe(row, {
        subtree: true,
        childList: true,
        attributes: true,
        attributeFilter: ['disabled', 'aria-disabled', 'tabindex', 'aria-hidden'],
      });
    });
    return () => {
      cancelAnimationFrame(frame);
      stopWaiting();
    };
  }, [settingId, visit]);

  return (
    <div className="terminal-page omc-settings-page">
      <PageHeader title={t('omc.title')} />
      <Workbench
        label={t('omc.sections_aria')}
        sections={OMC_SETTINGS_SECTIONS.map(({ id, labelKey }) => ({ id, label: t(labelKey), icon: SECTIONS[id].icon }))}
        currentId={sectionId}
        onSelect={openSection}
      >
        <div ref={mainRef} className="workbench-main">
          <SectionHeading
            level="section"
            as="h2"
            className="workbench-heading is-rail-named"
            title={t(OMC_SETTINGS_SECTIONS[index].labelKey)}
          />
          <div key={sectionId} className="workbench-section" data-enter={entrance}>
            <Content />
          </div>
        </div>
      </Workbench>
    </div>
  );
}
