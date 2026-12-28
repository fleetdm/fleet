import { escapeRegExp } from "lodash";

import { IHost } from "interfaces/host";

// The fields host search matches on, except emails, which hosts here lack.
const HOST_SEARCH_FIELDS = [
  "hostname",
  "computer_name",
  "uuid",
  "hardware_serial",
  "primary_ip",
  "public_ip",
] as const;

// For a term with a non-ASCII character after an ASCII one, host search also
// matches these fields with each non-ASCII character standing for any one
// character, so "Molly’s" finds "Molly's MacBook Pro".
const WILDCARD_FIELDS = ["hostname", "computer_name"] as const;

const isAscii = (char: string) => (char.codePointAt(0) ?? 0) <= 0x7f;

// Ignores case and Latin accents, close to the server's collation. NFC again
// keeps each character one code point, as the wildcards count them, for names
// stored composed.
const normalize = (value: string) =>
  value
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .normalize("NFC")
    .toLowerCase();

const wildcardPattern = (searchText: string) => {
  const chars = [...searchText];
  const hasWildcard = chars.some(
    (char, i) => i > 0 && !isAscii(char) && isAscii(chars[i - 1])
  );
  if (!hasWildcard) {
    return null;
  }
  return new RegExp(
    chars
      .map((char) => (isAscii(char) ? escapeRegExp(char.toLowerCase()) : "."))
      .join(""),
    "u"
  );
};

/** Returns a predicate that matches hosts the way host search does. */
// eslint-disable-next-line import/prefer-default-export
export const hostSearchMatcher = (searchText: string) => {
  const term = normalize(searchText);
  const pattern = wildcardPattern(searchText);
  return (host: IHost) =>
    HOST_SEARCH_FIELDS.some((field) => normalize(host[field]).includes(term)) ||
    (!!pattern &&
      WILDCARD_FIELDS.some((field) => pattern.test(normalize(host[field]))));
};
