import { render, screen } from "@testing-library/react";
import React from "react";

import { createMockHostCertificate } from "__mocks__/certificatesMock";

import CertificateDetailsModal from "./CertificateDetailsModal";

describe("CertificateDetailsModal", () => {
  it("shows whether the certificate is a certificate authority", () => {
    render(
      <CertificateDetailsModal
        certificate={createMockHostCertificate({ certificate_authority: true })}
        hostPlatform="darwin"
        onExit={jest.fn()}
      />
    );

    expect(screen.getByText("Basic constraints")).toBeVisible();
    expect(screen.getByText("Certificate authority:")).toBeVisible();
    expect(screen.getByText("Yes")).toBeVisible();
  });

  it("hides basic constraints for Windows hosts, which don't report them", () => {
    render(
      <CertificateDetailsModal
        certificate={createMockHostCertificate({
          certificate_authority: false,
        })}
        hostPlatform="windows"
        onExit={jest.fn()}
      />
    );

    expect(screen.queryByText("Basic constraints")).not.toBeInTheDocument();
    expect(
      screen.queryByText("Certificate authority:")
    ).not.toBeInTheDocument();
    expect(screen.queryByText("No")).not.toBeInTheDocument();
    expect(screen.getByText("Key info")).toBeVisible();
  });
});
