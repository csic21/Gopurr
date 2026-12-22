import { localeSettings, signal } from "nsh";
import { setLocale } from "nsh/i18n";

export type AppLanguage = "system" | "zh-Hans" | "en";

export const language = signal<AppLanguage>("system");
let appliedLocale: AppLanguage | null = null;

function matchLanguage(preferred: readonly string[]): "zh-Hans" | "en" {
  for (const tag of preferred) {
    const base = tag.toLowerCase().replace(/_/g, "-");
    if (
      base.startsWith("zh-hant") ||
      base.startsWith("zh-tw") ||
      base.startsWith("zh-hk") ||
      base.startsWith("zh-mo")
    ) {
      continue;
    }
    if (base === "zh" || base.startsWith("zh-")) return "zh-Hans";
    if (base.startsWith("en")) return "en";
  }
  return "en";
}

export function currentLanguage(): "zh-Hans" | "en" {
  const value = language();
  if (value === "zh-Hans" || value === "en") return value;
  return matchLanguage(localeSettings().languages);
}

export function tr(zh: string, en: string): string {
  return currentLanguage() === "zh-Hans" ? zh : en;
}

export function setAppLanguage(value: AppLanguage): void {
  if (language() !== value) language.set(value);
  if (appliedLocale === value) return;
  appliedLocale = value;
  setLocale(value === "system" ? null : value);
}
