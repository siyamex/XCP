/** What someone pastes as a domain, as a plain name: no https://, path, port, or leading www. */
export function cleanDomain(raw: string): string {
  const s = raw.trim().toLowerCase().replace(/^[a-z]+:\/\//, "").replace(/[/?#:].*$/, "").replace(/\.$/, "");
  return /^www\.[^.]+\./.test(s) ? s.slice(4) : s;
}

/** A username made from a domain, as WHM does: its first part, letters and digits, starting with a letter, 16 at most. */
export function suggestUsername(domain: string): string {
  return (cleanDomain(domain).split(".")[0] ?? "").replace(/[^a-z0-9]/g, "").replace(/^[0-9]+/, "").slice(0, 16);
}

/** Where a typed name belongs: below one of the account's domains (a subdomain) or on its own. A word without a dot goes below the first. */
export function placeDomain<D extends { name: string }>(raw: string, parents: readonly D[]): { name: string; parent?: D; label: string } {
  let name = cleanDomain(raw);
  if (name && !name.includes(".") && parents[0]) name += `.${parents[0].name}`;
  const parent = parents.filter((d) => name.endsWith(`.${d.name}`)).sort((a, b) => b.name.length - a.name.length)[0];
  return { name, parent, label: parent ? name.slice(0, -parent.name.length - 1) : name };
}

const PASSWORD_CHARS = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789";

export function generatePassword(): string {
  const out: string[] = [];
  const buf = new Uint8Array(64);
  while (out.length < 20) {
    crypto.getRandomValues(buf);
    for (const b of buf) if (b < 224 && out.length < 20) out.push(PASSWORD_CHARS[b % PASSWORD_CHARS.length]!); // 224 = 4 * 56: no bias
  }
  return out.join("");
}
