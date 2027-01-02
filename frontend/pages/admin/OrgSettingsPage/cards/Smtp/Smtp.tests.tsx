import { execFileSync } from "child_process";
import path from "path";

import { screen, waitFor, within } from "@testing-library/react";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import { renderWithSetup, createMockRouter } from "test/test-utils";

import Smtp, { validate } from "./Smtp";

describe("Smtp", () => {
  const mockHandleSubmit = jest.fn().mockResolvedValue(true);

  beforeEach(() => {
    jest.clearAllMocks();
  });

  it("draws the Auth method menu edge inside its box using the theme color", async () => {
    const { container, user } = renderWithSetup(
      <div className="org-settings">
        <div className="org-settings__side-nav">
          <Smtp
            appConfig={createMockConfig()}
            handleSubmit={mockHandleSubmit}
            isUpdatingSettings={false}
            router={createMockRouter()}
          />
        </div>
      </div>
    );
    await user.click(screen.getByText("Plain"));
    const menu = container.querySelector(
      ".smtp-auth-method .Select-menu-outer"
    );
    expect(menu).toBeInTheDocument();

    // JSDOM has no layout; compile the real stylesheet to check that the edge
    // occupies box space rather than relying on shadow ink outside scroll bounds.
    const repoRoot = path.resolve(__dirname, "../../../../../..");
    const css = execFileSync(
      process.execPath,
      [
        path.join(repoRoot, "node_modules/sass/sass.js"),
        "--stdin",
        `--load-path=${path.join(repoRoot, "frontend")}`,
        `--load-path=${path.join(repoRoot, "node_modules/bourbon/core")}`,
        "--silence-deprecation=import,slash-div,global-builtin",
      ],
      {
        encoding: "utf8",
        input: `@import "bourbon";
          @import "styles/helpers";
          @import "styles/var/breakpoints";
          @import "styles/var/colors";
          @import "styles/var/fonts";
          @import "styles/var/padding";
          @import "styles/var/mixins";
          @import "pages/admin/OrgSettingsPage/styles";`,
      }
    );
    const stylesheet = document.createElement("style");
    stylesheet.textContent = css;
    document.head.appendChild(stylesheet);
    try {
      const rule = Array.from(
        (stylesheet.sheet as CSSStyleSheet).cssRules
      ).find(
        (candidate) =>
          candidate instanceof CSSStyleRule &&
          candidate.selectorText.includes(".smtp-auth-method") &&
          menu?.matches(candidate.selectorText)
      ) as CSSStyleRule;
      expect(rule.style.getPropertyValue("border")).toBe(
        "1px solid var(--ui-fleet-black-10)"
      );
      expect(rule.style.getPropertyValue("box-shadow")).toBe("none");
      expect(
        container
          .querySelector(".dropdown__select:not(.smtp-auth-method)")
          ?.matches(rule.selectorText)
      ).toBe(false);
    } finally {
      stylesheet.remove();
    }
  });

  it.each(["Plain", "Cram MD5", "Login"])(
    "keeps %s visible and selectable in the Auth method menu",
    async (label) => {
      const { container, user } = renderWithSetup(
        <Smtp
          appConfig={createMockConfig()}
          handleSubmit={mockHandleSubmit}
          isUpdatingSettings={false}
          router={createMockRouter()}
        />
      );
      await user.click(screen.getByText("Plain"));
      const menu = container.querySelector(
        ".smtp-auth-method .Select-menu-outer"
      ) as HTMLElement;
      ["Plain", "Cram MD5", "Login"].forEach((option) => {
        expect(within(menu).getByText(option)).toBeVisible();
      });
      await user.click(within(menu).getByText(label));
      expect(
        container.querySelector(".smtp-auth-method .Select-menu-outer")
      ).not.toBeInTheDocument();
      expect(screen.getByText(label)).toBeVisible();
    }
  );

  it("hides the Auth method dropdown when authentication is disabled", async () => {
    const { user } = renderWithSetup(
      <Smtp
        appConfig={createMockConfig()}
        handleSubmit={mockHandleSubmit}
        isUpdatingSettings={false}
        router={createMockRouter()}
      />
    );
    await user.click(screen.getByText("Username and password"));
    await user.click(screen.getByText("None"));
    expect(screen.queryByText("Auth method")).not.toBeInTheDocument();
  });

  it("renders the STARTTLS guidance on hover of the SSL/TLS checkbox label", async () => {
    const mockConfig = createMockConfig();

    const { user } = renderWithSetup(
      <Smtp
        appConfig={mockConfig}
        handleSubmit={mockHandleSubmit}
        isUpdatingSettings={false}
        router={createMockRouter()}
      />
    );

    const label = screen.getByText("Use SSL/TLS to connect (recommended)");
    await user.hover(label);

    await waitFor(() => {
      expect(
        screen.getByText(/STARTTLS must first be disabled in/i)
      ).toBeInTheDocument();
    });
  });

  // Server and port must carry independent error copy, not share a key.
  describe("validate", () => {
    const baseFormData = {
      enableSMTP: true,
      smtpSenderAddress: "admin@example.com",
      smtpServer: "smtp.example.com",
      smtpPort: 587,
      smtpEnableSSLTLS: true,
      smtpAuthenticationType: "authtype_none",
      smtpUsername: "",
      smtpPassword: "",
      smtpAuthenticationMethod: "",
    };

    it("reports server and port errors independently", () => {
      const errors = validate({
        ...baseFormData,
        smtpServer: "",
        smtpPort: undefined,
      });

      expect(errors.smtpServer).toBe("Enter an SMTP server");
      expect(errors.smtpPort).toBe("Enter a server port");
    });

    it("accepts a valid sender address with surrounding whitespace", () => {
      const errors = validate({
        ...baseFormData,
        smtpSenderAddress: " admin@example.com ",
      });

      expect(errors.smtpSenderAddress).toBeUndefined();
    });

    it("still rejects an invalid sender address", () => {
      const errors = validate({
        ...baseFormData,
        smtpSenderAddress: " not-an-email ",
      });

      expect(errors.smtpSenderAddress).toBe("Enter a valid sender address");
    });

    it("reports only the missing field when the other is filled", () => {
      const errors = validate({ ...baseFormData, smtpPort: undefined });

      expect(errors.smtpPort).toBe("Enter a server port");
      expect(errors.smtpServer).toBeUndefined();
    });
  });
});
