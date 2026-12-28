import { render, screen } from "@testing-library/react";
import React from "react";

import VppRenewalMessage from "./VppRenewalMessage";

describe("VppRenewalMessage", () => {
  it("names the organization when one token has expired", () => {
    render(<VppRenewalMessage expired expiredOrgNames={["Acme Inc."]} />);
    expect(
      screen.getByText(
        "The Volume Purchasing Program (VPP) token for Acme Inc. has expired. You can’t add or install App Store apps from this token. Users with admin role can renew it."
      )
    ).toBeInTheDocument();
  });

  it("joins two expired organizations with 'and'", () => {
    render(
      <VppRenewalMessage
        expired
        expiredOrgNames={["Acme Inc.", "Globex Corp."]}
      />
    );
    expect(
      screen.getByText(
        "Volume Purchasing Program (VPP) tokens expired for Acme Inc. and Globex Corp. You can’t add or install App Store apps from these tokens. Users with admin role can renew it."
      )
    ).toBeInTheDocument();
  });

  it("joins three or more expired organizations with an Oxford comma", () => {
    render(
      <VppRenewalMessage
        expired
        expiredOrgNames={["Acme Inc.", "Globex Corp.", "Initech"]}
      />
    );
    expect(
      screen.getByText(
        "Volume Purchasing Program (VPP) tokens expired for Acme Inc., Globex Corp., and Initech. You can’t add or install App Store apps from these tokens. Users with admin role can renew it."
      )
    ).toBeInTheDocument();
  });

  it("lists every organization when four or more tokens have expired", () => {
    render(
      <VppRenewalMessage
        expired
        expiredOrgNames={["Acme Inc.", "Globex Corp.", "Initech", "Umbrella"]}
      />
    );
    expect(
      screen.getByText(
        "Volume Purchasing Program (VPP) tokens expired for Acme Inc., Globex Corp., Initech, and Umbrella. You can’t add or install App Store apps from these tokens. Users with admin role can renew it."
      )
    ).toBeInTheDocument();
  });

  it("keeps the expiring copy when no token has expired yet", () => {
    render(<VppRenewalMessage expired={false} />);
    expect(
      screen.getByText(/content token is less than 30 days from expiration/i)
    ).toBeInTheDocument();
  });
});
