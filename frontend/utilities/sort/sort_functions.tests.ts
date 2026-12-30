import sort from "./sort_functions";

describe("versionAsc function", () => {
  it("compares version segments numerically", () => {
    expect(sort.versionAsc("26.6", "26.10")).toEqual(-1);
    expect(sort.versionAsc("26.10", "26.6")).toEqual(1);
    expect(sort.versionAsc("26.6", "26.6")).toEqual(0);
  });

  it("sorts a missing version before any real version", () => {
    expect(sort.versionAsc(null, "26.6")).toEqual(-1);
    expect(sort.versionAsc(undefined, "26.6")).toEqual(-1);
    expect(sort.versionAsc("26.6", null)).toEqual(1);
    expect(sort.versionAsc(null, undefined)).toEqual(0);
  });
});

describe("naturalCaseInsensitiveAsc function", () => {
  it("ignores letter case", () => {
    expect(sort.naturalCaseInsensitiveAsc("apple", "Zebra")).toBeLessThan(0);
    expect(sort.naturalCaseInsensitiveAsc("Zebra", "apple")).toBeGreaterThan(0);
    expect(sort.naturalCaseInsensitiveAsc("ipad", "iPad")).toEqual(0);
  });

  it("compares numbers by value", () => {
    expect(sort.naturalCaseInsensitiveAsc("Label 2", "label 10")).toBeLessThan(
      0
    );
  });

  it("sorts a missing value first", () => {
    expect(sort.naturalCaseInsensitiveAsc(undefined, "a")).toBeLessThan(0);
    expect(sort.naturalCaseInsensitiveAsc(null, undefined)).toEqual(0);
  });
});
