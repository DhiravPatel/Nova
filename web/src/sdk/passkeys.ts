/** Passkeys of this browser. The server sends and receives the JSON forms of the standard. */

/** False in browsers without passkeys; then nothing about them is shown. */
export const passkeysHere = (): boolean =>
  globalThis.isSecureContext !== false && typeof globalThis.PublicKeyCredential === 'function' && typeof PublicKeyCredential.parseRequestOptionsFromJSON === 'function' && !!navigator.credentials;

/** Creates a passkey on this device. Throws a DOMException if the person or the device refuses. */
export async function createPasskey(options: PublicKeyCredentialCreationOptionsJSON): Promise<unknown> {
  const c = await navigator.credentials.create({ publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(options) });
  return (c as PublicKeyCredential).toJSON();
}

/** Lets the device sign a challenge. Throws a DOMException if the person or the device refuses. */
export async function askPasskey(options: PublicKeyCredentialRequestOptionsJSON): Promise<unknown> {
  const c = await navigator.credentials.get({ publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(options) });
  return (c as PublicKeyCredential).toJSON();
}
