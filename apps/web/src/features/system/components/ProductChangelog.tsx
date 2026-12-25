import { useTimeZone } from '../../../shared/utils/TimeZoneProvider';
import React from 'react';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { useQuery } from '@tanstack/react-query';
import dayjs from '../../../shared/utils/time';
import { ArrowRightOutlined, LinkOutlined } from '../../../shared/components/icons';
import { api } from '../../../shared/api/client';
import { useT } from '../../../shared/i18n';
import type { ReleaseProduct } from '../../../shared/types/system';
import { ListLoading } from '../../../shared/components/common/PageLoading';
import styles from '../SystemPage.module.css';
import { LoadFailure, Notice } from '../../../shared/components/feedback';
import { Tooltip } from '../../../shared/components/common/Tooltip';

const REMARK_PLUGINS = [remarkGfm];

/** The merged change log for one product, rendered as a drawer's content. */
interface ProductChangelogProps {
  product: ReleaseProduct;
}

export const ProductChangelog: React.FC<ProductChangelogProps> = ({ product }) => {
  useTimeZone();
  const t = useT();

  // Fetched only when this component exists, which the drawer decides: a request feed is
  // rate limited, so nothing here may run for a reader who has not asked for the log.
  const { data, isLoading, isError, error, refetch } = useQuery({
    queryKey: ['management-system-releases', product],
    queryFn: () => api.getSystemReleases(product),
    staleTime: 60000,
  });

  const markdownComponents = React.useMemo(() => ({
    a: ({ href, children, node: _node, ...props }: any) => (
      <a href={href} target="_blank" rel="noopener noreferrer" onClick={(e) => e.stopPropagation()} {...props}>
        {children}
      </a>
    ),
    img: ({ src, alt }: any) => (
      <a
        href={src}
        target="_blank"
        rel="noopener noreferrer"
        className={styles['image-link']}
        aria-label={alt || src}
      >
        [{t('sys.image_link')}: {alt || src}]
      </a>
    ),
  }), [t]);

  if (isLoading) return <ListLoading />;

  if (isError) {
    return <LoadFailure title={t('common.load_failed_title')} error={error} onRetry={() => void refetch()} />;
  }

  if (!data || data.releases.length === 0) {
    return <p className="m-0 text-fg-2">{t('sys.no_changelog_entries')}</p>;
  }

  return (
    <div className={styles['changelog-panel']}>
      {!data.range_complete && (
        <Notice
          tone="warning"
          description={t('sys.range_incomplete')}
        />
      )}

      {data.check_error && (
        <Notice
          tone="error"
          description={data.check_error}
        />
      )}

      {/* The range the log spans, from the build that is running to the newest release, with the
          repository it was read from. The drawer title already names the product. */}
      <div className={styles['changelog-summary']}>
        <div className={styles['changelog-range']}>
          {data.running_version && data.latest_version && (
            <span className={styles['changelog-versions']}>
              {/* The arrow is drawn for the eye; a screen reader hears which version is which. */}
              <span className="sr-only">{t('sys.current_version')}</span>
              {data.running_version}
              <ArrowRightOutlined className="rtl-mirror" aria-hidden="true" />
              <span className="sr-only">{t('sys.latest_version')}</span>
              <span className={styles['version-target']}>{data.latest_version}</span>
            </span>
          )}
          <span className={styles['changelog-count-label']}>{t('sys.changelog_count', { count: data.releases.length })}</span>
        </div>
        <a
          href={data.repository_url}
          target="_blank"
          rel="noopener noreferrer"
          className={styles['repo-link']}
          aria-label={t('sys.open_repo_link', { repo: data.repository })}
        >
          <span className="glyph-label">{data.repository}</span> <LinkOutlined />
        </a>
      </div>

      <ol className={styles['release-timeline']}>
        {data.releases.map((release) => (
          <li key={release.tag} className={styles['release-entry']}>
            {/* A release between the running build and the newest one is what an upgrade brings;
                its node is filled in the accent while the rest of the log keeps a hollow ring, so
                the difference survives without colour. */}
            <span
              className={`${styles['release-node']} ${release.in_range ? styles['release-node-in-range'] : ''}`}
              role={release.in_range ? 'img' : undefined}
              aria-label={release.in_range ? t('sys.changelog_in_range') : undefined}
              aria-hidden={release.in_range ? undefined : true}
            />
            <div className={styles['release-title-row']}>
              <div className={styles['release-tag-group']}>
                <span className={styles['release-tag']}>{release.tag}</span>
                {release.name && release.name !== release.tag && (
                  <span className={styles['release-name']}>{release.name}</span>
                )}
              </div>
              <div className={styles['release-meta']}>
                {release.published_at_ms > 0 && (
                  <span>{dayjs(release.published_at_ms).format('YYYY-MM-DD')}</span>
                )}
                <Tooltip title={t('sys.view_release_on_github', { tag: release.tag })}>
                  <a
                    href={release.html_url}
                    target="_blank"
                    rel="noopener noreferrer"
                    aria-label={t('sys.view_release_on_github', { tag: release.tag })}
                  >
                    <LinkOutlined />
                  </a>
                </Tooltip>
              </div>
            </div>

            {!release.body_available || !release.body ? (
              <div className={styles['release-notes-missing']}>{t('sys.notes_unavailable')}</div>
            ) : (
              <div className={styles['markdown-body']}>
                <ReactMarkdown remarkPlugins={REMARK_PLUGINS} components={markdownComponents}>
                  {release.body}
                </ReactMarkdown>
              </div>
            )}
          </li>
        ))}
      </ol>
    </div>
  );
};
