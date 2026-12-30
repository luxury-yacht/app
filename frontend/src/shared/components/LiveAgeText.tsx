import { useAgeClock } from '@shared/hooks/useAgeClock';
import type React from 'react';
import {
  type AgeTimestampInput,
  formatAge,
  formatAgeAgo,
  formatFullDate,
} from '@/utils/ageFormatter';

export const formatLiveAgeText = (
  timestamp: AgeTimestampInput,
  now: Date | string | number = Date.now(),
  fallback = '-'
): string => {
  const age = formatAge(timestamp, now);
  return age === '-' ? fallback : age;
};

export interface LiveAgeTextProps extends React.HTMLAttributes<HTMLSpanElement> {
  timestamp: AgeTimestampInput;
  fallback?: React.ReactNode;
  fullDateTitle?: boolean;
  title?: string;
  'data-gridtable-export-text'?: string;
}

export function LiveAgeText({
  timestamp,
  fallback = '-',
  fullDateTitle = false,
  title,
  ...spanProps
}: Readonly<LiveAgeTextProps>) {
  const now = useAgeClock(timestamp);
  const age = formatAge(timestamp, now);
  const hasAge = age !== '-';
  const text = hasAge ? age : fallback;
  const resolvedTitle = title ?? (fullDateTitle && hasAge ? formatFullDate(timestamp) : undefined);

  if (text === null || text === undefined || text === false) {
    return null;
  }

  return (
    <span {...spanProps} title={resolvedTitle}>
      {text}
    </span>
  );
}

/** How long ago a moment was, such as "12m ago", kept current while it shows. */
export const LiveAgeAgo = ({ timestamp }: Readonly<{ timestamp: number }>) => (
  <>{formatAgeAgo(timestamp, useAgeClock(timestamp))}</>
);
