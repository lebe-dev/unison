/** Whether the app hides the secrets it finds in the clipboard texts. */
const STORAGE_KEY = "unison.clipboard.maskSensitive";

/** storedValue returns the choice of the last session, on by default. */
function storedValue(): boolean {
  if (typeof localStorage === "undefined") {
    return true;
  }
  return localStorage.getItem(STORAGE_KEY) !== "false";
}

/** PrivacyStore keeps the display choices that belong to this device. */
class PrivacyStore {
  maskSensitive = $state(storedValue());

  /** setMaskSensitive stores the choice and applies it to every screen. */
  setMaskSensitive(value: boolean): void {
    this.maskSensitive = value;
    if (typeof localStorage !== "undefined") {
      localStorage.setItem(STORAGE_KEY, String(value));
    }
  }
}

/** privacy is the display state that keeps secrets out of sight. */
export const privacy = new PrivacyStore();
