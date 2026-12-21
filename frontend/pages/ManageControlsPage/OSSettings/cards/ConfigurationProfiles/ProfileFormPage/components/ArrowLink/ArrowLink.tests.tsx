import { fireEvent, render, screen } from "@testing-library/react";
import React from "react";

import { createMockRouter } from "test/test-utils";

import ArrowLink from "./ArrowLink";

const renderLink = (disabled = false) => {
  const router = createMockRouter();
  render(
    <ArrowLink router={router} path="/a?fleet_id=0" disabled={disabled}>
      Go
    </ArrowLink>
  );
  return { router, link: screen.getByRole("link", { name: "Go" }) };
};

describe("ArrowLink", () => {
  it("is a link to the path, and navigates in the app on a plain click", () => {
    const { router, link } = renderLink();
    expect(link).toHaveAttribute("href", "/a?fleet_id=0");
    fireEvent.click(link);
    expect(router.push).toHaveBeenCalledWith("/a?fleet_id=0");
  });

  it.each(["metaKey", "ctrlKey", "shiftKey", "altKey"])(
    "leaves a click with %s to the browser",
    (key) => {
      const { router, link } = renderLink();
      // true: the default action, opening the href, isn't prevented
      expect(fireEvent.click(link, { [key]: true })).toBe(true);
      expect(router.push).not.toHaveBeenCalled();
    }
  );

  it("doesn't navigate while disabled, even from a new tab", () => {
    const { router, link } = renderLink(true);
    expect(link).toHaveAttribute("aria-disabled", "true");
    expect(link).not.toHaveAttribute("href");
    expect(fireEvent.click(link)).toBe(false);
    expect(router.push).not.toHaveBeenCalled();
  });
});
