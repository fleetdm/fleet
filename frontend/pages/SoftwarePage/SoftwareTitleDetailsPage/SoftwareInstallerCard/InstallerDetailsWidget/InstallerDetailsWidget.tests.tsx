import { screen } from "@testing-library/react";
import React from "react";

import { InstallerType } from "interfaces/software";
import { createCustomRenderer } from "test/test-utils";

import InstallerDetailsWidget from "./InstallerDetailsWidget";

// Mock current time for time stamp test
beforeAll(() => {
  jest.useFakeTimers();
  jest.setSystemTime(new Date("2024-05-08T10:00:00Z"));
});

afterAll(() => {
  jest.useRealTimers();
});

const render = createCustomRenderer({ withBackendMock: true });

describe("InstallerDetailsWidget", () => {
  const defaultProps = {
    softwareName: "Test Software",
    installerType: "package" as InstallerType,
    addedTimestamp: "2024-05-06T10:00:00Z",
    version: "v1.2.3",
    isFma: false,
    isScriptPackage: false,
    androidPlayStoreId: undefined,
  };

  it("renders the package icon when installerType is 'package'", () => {
    render(<InstallerDetailsWidget {...defaultProps} />);
    expect(screen.queryByTestId("file-pkg-graphic")).toBeInTheDocument();
    expect(screen.queryByTestId("software-icon")).not.toBeInTheDocument();
  });

  it("renders the Python icon for a py_packages script package", () => {
    render(<InstallerDetailsWidget {...defaultProps} source="py_packages" />);
    expect(screen.queryByTestId("file-py-graphic")).toBeInTheDocument();
    expect(screen.queryByTestId("file-pkg-graphic")).not.toBeInTheDocument();
  });

  it("renders the generic package icon for other script sources", () => {
    render(<InstallerDetailsWidget {...defaultProps} source="sh_packages" />);
    expect(screen.queryByTestId("file-pkg-graphic")).toBeInTheDocument();
    expect(screen.queryByTestId("file-py-graphic")).not.toBeInTheDocument();
  });

  it("renders the Microsoft Store icon, not the Windows icon, for a Store app", () => {
    const { container } = render(
      <InstallerDetailsWidget
        {...defaultProps}
        installerType="app-store"
        msStoreId="9NBLGGH4NNS1"
      />
    );
    // The Microsoft Store icon is the only one with the four-color squares
    expect(container.querySelector('path[fill="#f25022"]')).toBeInTheDocument();
  });

  it("renders the software name", () => {
    render(<InstallerDetailsWidget {...defaultProps} />);
    expect(screen.getByText("Test Software")).toBeInTheDocument();
  });

  it("renders version info and relative time when addedTimestamp is present", () => {
    render(<InstallerDetailsWidget {...defaultProps} />);
    expect(screen.getByText("v1.2.3")).toBeInTheDocument();
    expect(screen.getByText(/2 days ago/i)).toBeInTheDocument();
  });

  it("does not render Version (unknown) info for a script package", () => {
    render(
      <InstallerDetailsWidget
        {...defaultProps}
        version={undefined}
        isScriptPackage
      />
    );
    expect(screen.queryByText(/Version \(unknown\)/i)).not.toBeInTheDocument();
    expect(screen.getByText(/2 days ago/i)).toBeInTheDocument();
  });

  it("renders Version (unknown) info for a non-script package with no version info", () => {
    render(
      <InstallerDetailsWidget
        {...defaultProps} // Includes isScriptPackage: false
        version={undefined}
      />
    );
    expect(screen.getByText(/Version \(unknown\)/i)).toBeInTheDocument();
    expect(screen.getByText(/2 days ago/i)).toBeInTheDocument();
  });

  it("renders only version info when addedTimestamp is not present", () => {
    render(
      <InstallerDetailsWidget {...defaultProps} addedTimestamp={undefined} />
    );
    expect(screen.queryByText(/2 days ago/i)).not.toBeInTheDocument();
  });

  it("applies additional className if provided", () => {
    render(
      <InstallerDetailsWidget {...defaultProps} className="extra-class" />
    );
    const rootDiv = document.querySelector(
      ".installer-details-widget.extra-class"
    );
    expect(rootDiv).toBeInTheDocument();
  });

  it("renders custom package label", () => {
    render(<InstallerDetailsWidget {...defaultProps} />);

    expect(screen.getByText(/custom package/i)).toBeInTheDocument();
  });

  it("renders FMA label", () => {
    render(<InstallerDetailsWidget {...defaultProps} isFma />);

    expect(screen.getByText(/Fleet-maintained/i)).toBeInTheDocument();
  });

  it("renders VPP label", () => {
    render(
      <InstallerDetailsWidget {...defaultProps} installerType="app-store" />
    );

    expect(screen.getByText(/App Store \(VPP\)/i)).toBeInTheDocument();
  });

  it("renders Google Play Store label and 'latest' for version", () => {
    render(
      <InstallerDetailsWidget
        {...defaultProps}
        installerType="app-store"
        androidPlayStoreId="com.android.appname"
      />
    );

    expect(screen.getByText(/Google Play Store/i)).toBeInTheDocument();
    expect(screen.getByText(/latest/i)).toBeInTheDocument();
  });

  it("renders Web app label and does not render Version (unknown) info for a Google playstore webapp", () => {
    render(
      <InstallerDetailsWidget
        {...defaultProps}
        version={undefined}
        installerType="app-store"
        androidPlayStoreId="com.google.enterprise.webapp.test"
      />
    );
    expect(screen.getByText(/Web app/i)).toBeInTheDocument();
    expect(screen.queryByText(/Version \(unknown\)/i)).not.toBeInTheDocument();
    expect(screen.getByText(/2 days ago/i)).toBeInTheDocument();
  });

  it("InstallerName disables tooltip if not truncated", () => {
    // useCheckTruncatedElement is mocked to return false
    render(<InstallerDetailsWidget {...defaultProps} />);
    // TooltipWrapper is mocked, so we just check that the child is rendered
    expect(screen.getByText("Test Software")).toBeInTheDocument();
  });
});
