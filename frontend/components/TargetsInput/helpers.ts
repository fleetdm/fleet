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

// Ignores case and Latin accents, close to the server's collation.
const normalize = (value: string) =>
  value
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .toLowerCase();

// eslint-disable-next-line import/prefer-default-export
export const hostMatchesSearch = (host: IHost, searchText: string) => {
  const term = normalize(searchText);
  return HOST_SEARCH_FIELDS.some((field) =>
    normalize(host[field]).includes(term)
  );
};
