import { applyWizard } from './wizard';

interface YouTubeConnectionRequest {
  /** Livestream room (rooms own their chat inputs). */
  room?: string;
  /** Existing role (the add-role wizard connects YouTube Live to one). */
  project?: string;
  language: string;
  target: string;
  apiKey?: string;
  allowFrom?: string;
  dryRun: boolean;
}

// The wizard accepts a broadcaster channel ID, a video ID, or a livestream URL as the target.
export function applyYouTubeConnection({ room, project, language, target, apiKey, allowFrom, dryRun }: YouTubeConnectionRequest) {
  return applyWizard({
    platform: 'youtube',
    language,
    ...(room ? { room, roles: [] } : { roles: [{ reuse_project: project ?? '' }] }),
    youtube: {
      broadcast: target.trim(),
      api_key: apiKey?.trim() || undefined,
      allow_from: allowFrom?.trim() || undefined,
    },
    dry_run: dryRun,
  });
}
