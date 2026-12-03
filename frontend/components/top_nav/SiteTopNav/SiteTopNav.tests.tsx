import { screen } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import createMockTeam from "__mocks__/teamMock";
import createMockUser from "__mocks__/userMock";
import { createCustomRenderer } from "test/test-utils";

import SiteTopNav from ".";

// Render react-router's <Link> as a plain anchor so nav targets can be asserted
// without a surrounding <Router>.
jest.mock("react-router", () => ({
  Link: ({ to, children }: { to: string; children: React.ReactNode }) => (
    <a href={to}>{children}</a>
  ),
}));

const urlLocation = {
  pathname: "queries/manage",
  search: "",
  query: {},
};

describe("SiteTopNav - component", () => {
  it("renders correct navigation for free global admin", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isPremiumTier: false,
          isGlobalAdmin: true,
        },
      },
    });

    render(
      <SiteTopNav
        config={createMockConfig()}
        currentUser={createMockUser()}
        location={urlLocation}
        onLogoutUser={noop}
        onUserMenuItemClick={noop}
      />
    );

    expect(screen.getByText(/hosts/i)).toBeInTheDocument();
    expect(screen.getByText(/controls/i)).toBeInTheDocument();
    expect(screen.getByText(/software/i)).toBeInTheDocument();
    expect(screen.getByText(/reports/i)).toBeInTheDocument();
    expect(screen.getByText(/policies/i)).toBeInTheDocument();
  });

  it("renders correct navigation for free global maintainer", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isPremiumTier: false,
          isGlobalMaintainer: true,
        },
      },
    });

    render(
      <SiteTopNav
        config={createMockConfig()}
        currentUser={createMockUser({
          role: "maintainer",
          global_role: "maintainer",
        })}
        location={urlLocation}
        onLogoutUser={noop}
        onUserMenuItemClick={noop}
      />
    );

    expect(screen.getByText(/hosts/i)).toBeInTheDocument();
    expect(screen.getByText(/controls/i)).toBeInTheDocument();
    expect(screen.getByText(/software/i)).toBeInTheDocument();
    expect(screen.getByText(/reports/i)).toBeInTheDocument();
    expect(screen.getByText(/policies/i)).toBeInTheDocument();
  });

  it("renders correct navigation for free global observer", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isPremiumTier: false,
        },
      },
    });

    render(
      <SiteTopNav
        config={createMockConfig()}
        currentUser={createMockUser({
          role: "observer",
          global_role: "observer",
        })}
        location={urlLocation}
        onLogoutUser={noop}
        onUserMenuItemClick={noop}
      />
    );

    expect(screen.getByText(/hosts/i)).toBeInTheDocument();
    expect(screen.getByText(/software/i)).toBeInTheDocument();
    expect(screen.getByText(/reports/i)).toBeInTheDocument();
    expect(screen.getByText(/policies/i)).toBeInTheDocument();

    expect(screen.queryByText(/controls/i)).not.toBeInTheDocument();
  });

  it("renders correct navigation for premium global admin", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isPremiumTier: true,
          isGlobalAdmin: true,
        },
      },
    });

    render(
      <SiteTopNav
        config={createMockConfig()}
        currentUser={createMockUser()}
        location={urlLocation}
        onLogoutUser={noop}
        onUserMenuItemClick={noop}
      />
    );

    expect(screen.getByText(/hosts/i)).toBeInTheDocument();
    expect(screen.getByText(/controls/i)).toBeInTheDocument();
    expect(screen.getByText(/software/i)).toBeInTheDocument();
    expect(screen.getByText(/reports/i)).toBeInTheDocument();
    expect(screen.getByText(/policies/i)).toBeInTheDocument();
  });

  it("renders correct navigation for premium global maintainer", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isPremiumTier: true,
          isGlobalMaintainer: true,
        },
      },
    });

    render(
      <SiteTopNav
        config={createMockConfig()}
        currentUser={createMockUser({
          role: "maintainer",
          global_role: "maintainer",
        })}
        location={urlLocation}
        onLogoutUser={noop}
        onUserMenuItemClick={noop}
      />
    );

    expect(screen.getByText(/hosts/i)).toBeInTheDocument();
    expect(screen.getByText(/controls/i)).toBeInTheDocument();
    expect(screen.getByText(/software/i)).toBeInTheDocument();
    expect(screen.getByText(/reports/i)).toBeInTheDocument();
    expect(screen.getByText(/policies/i)).toBeInTheDocument();
  });

  it("renders correct navigation for premium global observer", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isPremiumTier: true,
        },
      },
    });

    render(
      <SiteTopNav
        config={createMockConfig()}
        currentUser={createMockUser({
          role: "observer",
          global_role: "observer",
        })}
        location={urlLocation}
        onLogoutUser={noop}
        onUserMenuItemClick={noop}
      />
    );

    expect(screen.getByText(/hosts/i)).toBeInTheDocument();
    expect(screen.getByText(/software/i)).toBeInTheDocument();
    expect(screen.getByText(/reports/i)).toBeInTheDocument();
    expect(screen.getByText(/policies/i)).toBeInTheDocument();

    expect(screen.queryByText(/controls/i)).not.toBeInTheDocument();
  });

  it("renders correct navigation for premium team admin", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isPremiumTier: true,
          isAnyTeamAdmin: true,
        },
      },
    });

    render(
      <SiteTopNav
        config={createMockConfig()}
        currentUser={createMockUser({
          global_role: "",
          fleets: [createMockTeam({ role: "admin" })],
        })}
        location={urlLocation}
        onLogoutUser={noop}
        onUserMenuItemClick={noop}
      />
    );

    expect(screen.getByText(/hosts/i)).toBeInTheDocument();
    expect(screen.getByText(/controls/i)).toBeInTheDocument();
    expect(screen.getByText(/software/i)).toBeInTheDocument();
    expect(screen.getByText(/reports/i)).toBeInTheDocument();
    expect(screen.getByText(/policies/i)).toBeInTheDocument();
  });

  it("renders correct navigation for premium team maintainer", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isPremiumTier: true,
          isAnyTeamMaintainer: true,
        },
      },
    });

    render(
      <SiteTopNav
        config={createMockConfig()}
        currentUser={createMockUser({
          role: "maintainer",
          global_role: "",
        })}
        location={urlLocation}
        onLogoutUser={noop}
        onUserMenuItemClick={noop}
      />
    );

    expect(screen.getByText(/hosts/i)).toBeInTheDocument();
    expect(screen.getByText(/controls/i)).toBeInTheDocument();
    expect(screen.getByText(/software/i)).toBeInTheDocument();
    expect(screen.getByText(/reports/i)).toBeInTheDocument();
    expect(screen.getByText(/policies/i)).toBeInTheDocument();
  });

  it("renders correct navigation for premium team observer", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isPremiumTier: true,
        },
      },
    });

    render(
      <SiteTopNav
        config={createMockConfig()}
        currentUser={createMockUser({
          role: "observer",
          global_role: "",
        })}
        location={urlLocation}
        onLogoutUser={noop}
        onUserMenuItemClick={noop}
      />
    );

    expect(screen.getByText(/hosts/i)).toBeInTheDocument();
    expect(screen.getByText(/software/i)).toBeInTheDocument();
    expect(screen.getByText(/reports/i)).toBeInTheDocument();
    expect(screen.getByText(/policies/i)).toBeInTheDocument();

    expect(screen.queryByText(/controls/i)).not.toBeInTheDocument();
  });

  describe("Hosts link", () => {
    const renderAt = (pathname: string, query = {}) => {
      const render = createCustomRenderer({
        context: { app: { isGlobalAdmin: true } },
      });
      render(
        <SiteTopNav
          config={createMockConfig()}
          currentUser={createMockUser()}
          location={{ pathname, query }}
          onLogoutUser={noop}
          onUserMenuItemClick={noop}
        />
      );
      return screen.getByRole("link", { name: "Hosts" });
    };

    it.each([
      "/hosts/12/details",
      "/hosts/12/software/inventory",
      "/hosts/12/reports/3",
      "/hosts/999999/details",
      "/hosts/abc/details",
      "/hosts/-1/details",
      "/hosts/abc",
    ])("goes to the host list from %s", (pathname) => {
      expect(renderAt(pathname)).toHaveAttribute("href", "/hosts/manage");
    });

    it("resets filters on the host list", () => {
      expect(renderAt("/hosts/manage", { status: "online" })).toHaveAttribute(
        "href",
        "/hosts/manage"
      );
    });

    it("keeps the label but resets filters on a label's host list", () => {
      expect(
        renderAt("/hosts/manage/labels/7", { status: "online" })
      ).toHaveAttribute("href", "/hosts/manage/labels/7");
    });
  });
});
