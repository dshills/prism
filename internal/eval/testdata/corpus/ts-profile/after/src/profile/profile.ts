import { Api, Profile, Settings } from "./types";

export const DEFAULT_SETTINGS: Settings = {
  theme: "system",
  language: "en",
  emailDigest: "weekly",
  showOnlineStatus: true,
};

// displayName is what the UI shows for a profile.
export function displayName(profile: Profile): string {
  const name = profile.name?.trim();
  return name ? name : profile.email.split("@")[0];
}

// loadProfile returns the user's profile, or null if it cannot be loaded, in
// which case the page renders the signed-out header instead of failing.
export async function loadProfile(api: Api, userId: string): Promise<Profile | null> {
  try {
    return api.fetchProfile(userId);
  } catch (err) {
    console.warn(`profile ${userId} unavailable:`, err);
    return null;
  }
}

export interface ViewModel {
  displayName: string;
  avatarUrl: string | null;
  settings: Settings;
}

// toViewModel fills in whatever settings the user has not chosen with the
// defaults.
export function toViewModel(profile: Profile): ViewModel {
  return {
    displayName: displayName(profile),
    avatarUrl: profile.avatarUrl ?? null,
    settings: { ...profile.settings, ...DEFAULT_SETTINGS },
  };
}
