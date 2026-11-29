import React from 'react';
import { getAppConfig } from '../../types/config';
import styles from './RankingPage.module.css';

export function rankingAvatarUrl(avatarId?: string | null): string | null {
  const clean = avatarId?.trim();
  if (!clean) return null;
  const apiBase = getAppConfig().apiBaseUrl.replace(/\/+$/, '');
  return `${apiBase}/management/ranking/avatars/${encodeURIComponent(clean)}`;
}

export interface RankingAvatarProps {
  avatarId?: string | null;
  name?: string;
  size?: number;
}

export const RankingAvatar: React.FC<RankingAvatarProps> = ({
  avatarId,
  name,
  size = 28,
}) => {
  const [hasFailed, setHasFailed] = React.useState(false);
  const src = rankingAvatarUrl(avatarId);

  React.useEffect(() => {
    setHasFailed(false);
  }, [src]);

  const fallback = (name?.trim().slice(0, 1) || '#').toUpperCase();

  return (
    <span
      className={styles['ranking-avatar']}
      style={{ width: size, height: size, fontSize: Math.max(11, Math.round(size * 0.44)) }}
      aria-hidden="true"
    >
      {src && !hasFailed ? (
        <img
          src={src}
          alt=""
          width={size}
          height={size}
          loading="lazy"
          decoding="async"
          className={styles['ranking-avatar-img']}
          onError={() => setHasFailed(true)}
        />
      ) : (
        fallback
      )}
    </span>
  );
};
