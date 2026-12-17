import React from 'react';
import { useT } from '../../../shared/i18n';
import type { PluginItem } from '../../../shared/types/plugin';
import { CopyButton } from '../../../shared/components/common/CopyButton';
import { FactList, type Fact } from '../../../shared/components/common/FactList';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import { Tag } from '../../../shared/components/common/Tag';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { pluginRuntimeIdentity, shortArtifactDigest } from './pluginRuntime';
import styles from './Plugins.module.css';

interface PluginRuntimeDetailsProps {
  plugin: PluginItem;
  /** The name the drawer head shows, so the routes hint names the plugin that owns them. */
  name: string;
}

/**
 * What CPA v8.1.29+ reports about the copy of a plugin it has loaded: the generation and
 * artifact digest that scoped route calls are pinned to, its runtime priority, and the
 * management routes it serves. An older gateway reports none of it, and the section is
 * left out rather than drawn empty; a plugin that serves no routes (switched off or fused)
 * says so, because an empty list on a gateway that reports routes is a fact of its own.
 *
 * Whether the plugin runs or is fused is the drawer head's state label, not repeated here.
 */
export function PluginRuntimeDetails({ plugin, name }: PluginRuntimeDetailsProps) {
  const t = useT();
  const routesHeadingId = React.useId();
  const identity = pluginRuntimeIdentity(plugin);
  const routes = plugin.management_routes;
  if (!identity && routes === undefined) return null;

  const facts: Fact[] = [];
  if (identity?.generation !== undefined) {
    const generation = identity.generation;
    facts.push({
      key: 'generation',
      label: t('plugin.runtime_generation'),
      value: (
        <span className={styles['runtime-copyable']}>
          <span className={styles['runtime-mono']}>{generation}</span>
          <CopyButton text={generation} label={t('plugin.runtime_generation_copy')} />
        </span>
      ),
    });
  }
  if (identity?.artifactSHA256) {
    const digest = identity.artifactSHA256;
    facts.push({
      key: 'artifact',
      label: t('plugin.runtime_artifact'),
      value: (
        <span className={styles['runtime-copyable']}>
          <Tooltip title={<span className={styles['runtime-digest']}>{digest}</span>}>
            <span className={`${styles['runtime-mono']} ${styles['state-hint']}`} tabIndex={0}>
              {shortArtifactDigest(digest)}
            </span>
          </Tooltip>
          <CopyButton text={digest} label={t('plugin.runtime_artifact_copy')} />
        </span>
      ),
    });
  }
  if (identity?.priority !== undefined) {
    facts.push({ key: 'priority', label: t('plugin.runtime_priority'), value: identity.priority });
  }

  return (
    <section className={styles['config-section']} data-plugin-runtime>
      <SectionHeading className={styles['config-section-title']} title={t('plugin.runtime_heading')} hint={identity ? t('plugin.runtime_hint') : undefined} />
      {facts.length > 0 && <FactList facts={facts} emphasis="quiet" className={styles['runtime-facts']} />}
      {routes !== undefined && (
        <div className={styles['runtime-routes']}>
          <SectionHeading
            level="label"
            as="h4"
            id={routesHeadingId}
            className={styles['config-section-title']}
            title={t('plugin.routes_heading')}
            count={routes.length > 0 ? routes.length : undefined}
            hint={t('plugin.routes_hint', { name })}
          />
          {routes.length === 0 ? (
            <p className={styles['route-empty']}>{t('plugin.routes_empty')}</p>
          ) : (
            <ul className={styles['route-list']} aria-labelledby={routesHeadingId}>
              {routes.map((route) => (
                <li key={`${route.method} ${route.path}`} className={styles['route-row']}>
                  <Tag size="small" className={styles['route-method']}>{route.method}</Tag>
                  <span className={styles['route-path']}>{route.path}</span>
                  <CopyButton text={route.path} label={t('plugin.routes_copy')} />
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </section>
  );
}
