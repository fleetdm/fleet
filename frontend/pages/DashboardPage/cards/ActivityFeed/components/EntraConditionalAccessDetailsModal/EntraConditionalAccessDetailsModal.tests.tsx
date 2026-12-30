import { render, screen } from "@testing-library/react";
import React from "react";

import EntraConditionalAccessDetailsModal from "./EntraConditionalAccessDetailsModal";

describe("EntraConditionalAccessDetailsModal", () => {
  it.each([
    [
      true,
      false,
      "Anna Chao turned on Microsoft Entra conditional access for iOS/iPadOS hosts, without additional checks.",
    ],
    [
      true,
      true,
      "Anna Chao turned on Microsoft Entra conditional access for iOS/iPadOS hosts, with additional checks.",
    ],
    [
      false,
      false,
      "Anna Chao turned off Microsoft Entra conditional access for iOS/iPadOS hosts.",
    ],
    [
      false,
      true,
      "Anna Chao turned off Microsoft Entra conditional access for iOS/iPadOS hosts.",
    ],
  ])(
    "describes the saved settings when enabled is %s and additional checks is %s",
    (enabled, additionalChecks, sentence) => {
      render(
        <EntraConditionalAccessDetailsModal
          details={{
            enable_ios_ipados: enabled,
            require_additional_checks: additionalChecks,
            actor_full_name: "Anna Chao",
          }}
          onCancel={jest.fn()}
        />
      );

      expect(screen.getByText("Anna Chao").parentElement).toHaveTextContent(
        sentence
      );
      expect(screen.getByRole("link", { name: /Learn more/ })).toHaveAttribute(
        "href",
        "https://fleetdm.com/learn-more-about/entra-additional-checks"
      );
    }
  );

  it("attributes the change to Fleet when Fleet initiated it", () => {
    render(
      <EntraConditionalAccessDetailsModal
        details={{ enable_ios_ipados: true, fleet_initiated: true }}
        onCancel={jest.fn()}
      />
    );

    expect(screen.getByText("Fleet")).toBeInTheDocument();
  });
});
