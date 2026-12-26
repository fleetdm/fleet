import { fireEvent, screen } from "@testing-library/react";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import { createCustomRenderer } from "test/test-utils";

import CommandPaletteLoader from "./index";

// cmdk uses scrollIntoView which JSDOM doesn't implement
Element.prototype.scrollIntoView = jest.fn();

const originalPlatformDescriptor = Object.getOwnPropertyDescriptor(
  window.navigator,
  "platform"
);
beforeEach(() =>
  Object.defineProperty(window.navigator, "platform", {
    value: "MacIntel",
    configurable: true,
  })
);
afterEach(() => {
  if (originalPlatformDescriptor) {
    Object.defineProperty(
      window.navigator,
      "platform",
      originalPlatformDescriptor
    );
  } else {
    delete (window.navigator as { platform?: string }).platform;
  }
});

const renderWithAccess = (isNoAccess: boolean) =>
  createCustomRenderer({
    withBackendMock: true,
    context: {
      app: {
        currentUser: {
          id: 1,
          name: "Test User",
          email: "test@fleet.co",
          global_role: isNoAccess ? null : "admin",
        },
        config: createMockConfig(),
        isGlobalAdmin: !isNoAccess,
        isNoAccess,
        availableTeams: [],
      },
    },
  })(<CommandPaletteLoader />);

describe("CommandPaletteLoader", () => {
  it("opens the palette when Cmd+K is pressed before the palette has loaded", async () => {
    renderWithAccess(false);

    const notPrevented = fireEvent.keyDown(document, {
      key: "k",
      metaKey: true,
    });

    expect(notPrevented).toBe(false);
    expect(
      await screen.findByPlaceholderText(/search/i, undefined, {
        timeout: 5000,
      })
    ).toBeInTheDocument();
  });

  it("leaves Cmd+K alone for users with no access", () => {
    renderWithAccess(true);

    const notPrevented = fireEvent.keyDown(document, {
      key: "k",
      metaKey: true,
    });

    expect(notPrevented).toBe(true);
    expect(screen.queryByPlaceholderText(/search/i)).not.toBeInTheDocument();
  });
});
