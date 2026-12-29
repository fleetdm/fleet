import { render, screen } from "@testing-library/react";
import React from "react";

import VppRenewalMessage from "./VppRenewalMessage";

describe("VppRenewalMessage", () => {
  it("names the organization unit when one token has expired", () => {
    render(<VppRenewalMessage expired expiredOrgUnits={["Engineering"]} />);
    expect(
      screen.getByText(
        "The Volume Purchasing Program (VPP) token for Engineering has expired. You can’t add or install App Store apps from this token. Users with admin role can renew it."
      )
    ).toBeInTheDocument();
  });

  it("joins two expired organization units with 'and'", () => {
    render(
      <VppRenewalMessage expired expiredOrgUnits={["Engineering", "Sales"]} />
    );
    expect(
      screen.getByText(
        "Volume Purchasing Program (VPP) tokens expired for Engineering and Sales. You can’t add or install App Store apps from these tokens. Users with admin role can renew it."
      )
    ).toBeInTheDocument();
  });

  it("joins three or more expired organization units with an Oxford comma", () => {
    render(
      <VppRenewalMessage
        expired
        expiredOrgUnits={["Engineering", "Sales", "Marketing"]}
      />
    );
    expect(
      screen.getByText(
        "Volume Purchasing Program (VPP) tokens expired for Engineering, Sales, and Marketing. You can’t add or install App Store apps from these tokens. Users with admin role can renew it."
      )
    ).toBeInTheDocument();
  });

  it("lists every organization unit when four or more tokens have expired", () => {
    render(
      <VppRenewalMessage
        expired
        expiredOrgUnits={["Engineering", "Sales", "Marketing", "Support Dept."]}
      />
    );
    expect(
      screen.getByText(
        "Volume Purchasing Program (VPP) tokens expired for Engineering, Sales, Marketing, and Support Dept. You can’t add or install App Store apps from these tokens. Users with admin role can renew it."
      )
    ).toBeInTheDocument();
  });

  it.each([[[""]], [["   "]], [["Engineering", ""]]])(
    "uses the unnamed expired copy when an organization unit is blank (%j)",
    (expiredOrgUnits) => {
      render(<VppRenewalMessage expired expiredOrgUnits={expiredOrgUnits} />);
      expect(
        screen.getByText(
          "Your Volume Purchasing Program (VPP) content token has expired. You can’t add or install App Store apps. Users with the admin role in Fleet can renew VPP."
        )
      ).toBeInTheDocument();
    }
  );

  it("keeps the expiring copy when no token has expired yet", () => {
    render(<VppRenewalMessage expired={false} />);
    expect(
      screen.getByText(/content token is less than 30 days from expiration/i)
    ).toBeInTheDocument();
  });
});
