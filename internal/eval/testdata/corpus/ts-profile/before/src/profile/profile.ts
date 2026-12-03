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
