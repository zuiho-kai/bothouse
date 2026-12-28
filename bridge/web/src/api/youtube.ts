import { applyWizard } from './wizard';

interface YouTubeConnectionRequest {
  room: string;
  language: string;
  target: string;
  apiKey?: string;
  allowFrom?: string;
  dryRun: boolean;
}

// The wizard accepts a broadcaster channel ID, a video ID, or a livestream URL as the target.
export function applyYouTubeConnection({ room, language, target, apiKey, allowFrom, dryRun }: YouTubeConnectionRequest) {
  return applyWizard({
    platform: 'youtube',
    language,
    room, roles: [],
    youtube: {
      broadcast: target.trim(),
      api_key: apiKey?.trim() || undefined,
      allow_from: allowFrom?.trim() || undefined,
    },
    dry_run: dryRun,
  });
}
