import React from 'react';
import { getAppConfig } from '../../shared/types/config';
import styles from './RankingPage.module.css';

const GITHUB_AVATAR_PREFIX = 'https://avatars.githubusercontent.com/u/';
const GITHUB_AVATAR_PATTERN = /^https:\/\/avatars\.githubusercontent\.com\/u\/([1-9]\d{0,18})(?:\?v=(\d{1,6}))?$/;

let cachedRawApiBase: string | undefined;
let cachedTrimmedApiBase = '';

function rankingApiBase(): string {
  const raw = getAppConfig().apiBaseUrl;
  if (raw !== cachedRawApiBase) {
    cachedRawApiBase = raw;
    cachedTrimmedApiBase = raw.replace(/\/+$/, '');
  }
  return cachedTrimmedApiBase;
}

/** The console's proxy for a seat's GitHub avatar, or null when the URL is not GitHub's account-avatar shape. */
export function rankingGitHubAvatarUrl(avatarUrl?: string | null): string | null {
  if (!avatarUrl) return null;
  const trimmed = avatarUrl.trim();
  if (!trimmed.startsWith(GITHUB_AVATAR_PREFIX)) return null;
  const match = GITHUB_AVATAR_PATTERN.exec(trimmed);
  if (!match) return null;
  const version = match[2] ? `?v=${match[2]}` : '';
  return `${rankingApiBase()}/management/ranking/avatars/github/${match[1]}${version}`;
}

export function rankingAvatarUrl(avatarId?: string | null): string | null {
  if (!avatarId) return null;
  const clean = avatarId.trim();
  if (!clean) return null;
  return `${rankingApiBase()}/management/ranking/avatars/${encodeURIComponent(clean)}`;
}

export interface RankingAvatarProps {
  /** The seat's GitHub avatar, shown first. */
  avatarUrl?: string | null;
  /** The ranking service's own avatar, shown when the GitHub one is missing or fails to load. */
  avatarId?: string | null;
  name?: string;
  size?: number;
}

export const RankingAvatar: React.FC<RankingAvatarProps> = React.memo(({
  avatarUrl,
  avatarId,
  name,
  size = 28,
}) => {
  const githubSrc = rankingGitHubAvatarUrl(avatarUrl);
  const catalogSrc = rankingAvatarUrl(avatarId);
  const sourcesKey = `${githubSrc ?? ''}|${catalogSrc ?? ''}`;
  const [failed, setFailed] = React.useState<{ key: string; count: number }>({ key: sourcesKey, count: 0 });
  const failedCount = failed.key === sourcesKey ? failed.count : 0;
  const src = failedCount === 0
    ? (githubSrc ?? catalogSrc)
    : failedCount === 1 && githubSrc
      ? catalogSrc
      : null;

  const fallback = (name?.trim().slice(0, 1) || '#').toUpperCase();

  return (
    <span
      className={styles['ranking-avatar']}
      style={{ width: size, height: size, fontSize: Math.max(11, Math.round(size * 0.44)) }}
      aria-hidden="true"
    >
      {src ? (
        <img
          key={src}
          src={src}
          alt=""
          width={size}
          height={size}
          loading="lazy"
          decoding="async"
          className={styles['ranking-avatar-img']}
          onError={() => setFailed({ key: sourcesKey, count: failedCount + 1 })}
        />
      ) : (
        fallback
      )}
    </span>
  );
});
