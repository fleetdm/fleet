import { DEFAULT_OSQUERY_TABLE } from "interfaces/osquery_table";

import { findOsqueryTable } from "./osquery_tables";

describe("findOsqueryTable", () => {
  it("returns the table with the given name", () => {
    expect(findOsqueryTable("processes").name).toBe("processes");
  });

  it("returns the default table for an unknown name", () => {
    expect(findOsqueryTable("not_a_table")).toBe(DEFAULT_OSQUERY_TABLE);
  });
});
