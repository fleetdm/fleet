import { screen, waitFor } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import { createMockCertificateAuthorityPartial } from "__mocks__/certificatesMock";
import ToastNotification from "components/ToastNotification";
import { renderWithSetup } from "test/test-utils";

import EJBCAForm, { EMPTY_EJBCA_FORM_DATA } from "./EJBCAForm";
import { readFileAsBase64 } from "./helpers";

jest.mock("./helpers", () => {
  const actual = jest.requireActual("./helpers");
  return { ...actual, readFileAsBase64: jest.fn(actual.readFileAsBase64) };
});

const getFileInput = (container: HTMLElement) =>
  container.querySelector('input[type="file"]') as HTMLInputElement;

const p12File = () =>
  new File([new Uint8Array([1, 2, 3])], "client.p12", {
    type: "application/x-pkcs12",
  });

describe("EJBCAForm", () => {
  it("shows the errors on submit, without submitting, and checks the name against the other CAs", async () => {
    const onSubmit = jest.fn();
    const { user } = renderWithSetup(
      <EJBCAForm
        certAuthorities={[
          createMockCertificateAuthorityPartial({
            name: "Taken_Name",
            type: "custom_scep_proxy",
          }),
        ]}
        submitBtnText="Add CA"
        onSubmit={onSubmit}
        onCancel={noop}
      />
    );

    // the button stays enabled, so that clicking it shows what is missing
    await user.click(screen.getByRole("button", { name: "Add CA" }));
    expect(screen.getByText("Enter a URL")).toBeVisible();

    // a field's error replaces its label
    await user.type(screen.getByLabelText("Enter a name"), "taken_name");
    await user.click(screen.getByRole("button", { name: "Add CA" }));
    expect(
      screen.getByText(
        "Enter a name that isn't used by another certificate authority"
      )
    ).toBeVisible();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it("submits what was entered, with the client certificate as base64", async () => {
    const onSubmit = jest.fn();
    const { user, container } = renderWithSetup(
      <EJBCAForm submitBtnText="Add CA" onSubmit={onSubmit} onCancel={noop} />
    );

    await user.type(screen.getByLabelText("Name"), "WIFI_CERTIFICATE");
    await user.type(screen.getByLabelText("URL"), "https://ejbca.example.com");
    await user.upload(getFileInput(container), p12File());
    await user.type(
      screen.getByLabelText("Client certificate password"),
      " p12-password "
    );
    await user.type(screen.getByLabelText("CA name"), "ManagementCA");
    await user.type(
      screen.getByLabelText("Certificate profile name"),
      "ENDUSER"
    );
    await user.type(screen.getByLabelText("End entity profile name"), "EMPTY");
    await user.type(
      screen.getByLabelText("Certificate common name (CN)"),
      "$FLEET_VAR_HOST_HARDWARE_SERIAL"
    );
    await user.click(screen.getByRole("button", { name: "Add CA" }));

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
    expect(onSubmit).toHaveBeenCalledWith({
      ...EMPTY_EJBCA_FORM_DATA,
      name: "WIFI_CERTIFICATE",
      url: "https://ejbca.example.com",
      clientP12: "AQID",
      // the password is sent as typed, spaces included
      password: " p12-password ",
      caName: "ManagementCA",
      certificateProfileName: "ENDUSER",
      endEntityProfileName: "EMPTY",
      commonName: "$FLEET_VAR_HOST_HARDWARE_SERIAL",
    });
  });

  it("shows the errors that the server reported, and drops the one of the client certificate when a file is selected", async () => {
    const passwordError = "The PKCS#12 password is incorrect";
    const clientP12Error = "The client certificate expired on 2020-01-01";
    const { user, container } = renderWithSetup(
      <EJBCAForm
        serverErrors={{ password: passwordError, clientP12: clientP12Error }}
        submitBtnText="Add CA"
        onSubmit={noop}
        onCancel={noop}
      />
    );
    expect(screen.getByText(passwordError)).toBeVisible();
    expect(screen.getByText(clientP12Error)).toBeVisible();

    await user.upload(getFileInput(container), p12File());
    // the file is read asynchronously, which can take longer than the default wait on a loaded CI runner
    await waitFor(
      () => expect(screen.queryByText(clientP12Error)).not.toBeInTheDocument(),
      { timeout: 5000 }
    );
    expect(screen.getByText(passwordError)).toBeVisible();
  });

  it("links the guide in a Fleet 5 removed variable error, next to the field and in the toast", async () => {
    const guideURL = "https://fleetdm.com/learn-more-about/fleet-5-upgrade";
    renderWithSetup(
      <>
        <ToastNotification />
        <EJBCAForm
          serverErrors={{
            commonName: `The "$FLEET_VAR_HOST_END_USER_EMAIL_IDP" variable is not available anymore. What to use instead: ${guideURL}`,
          }}
          submitBtnText="Add CA"
          onSubmit={noop}
          onCancel={noop}
        />
      </>
    );

    await waitFor(() =>
      expect(screen.getAllByRole("link", { name: "Learn more" })).toHaveLength(
        2
      )
    );
    const links = screen.getAllByRole("link", { name: "Learn more" });
    expect(links.filter((link) => link.closest("label"))).toHaveLength(1);
    links.forEach((link) => expect(link).toHaveAttribute("href", guideURL));
  });

  describe("when editing", () => {
    const editProps = {
      editingCertAuthorityId: 1,
      initialFormData: {
        ...EMPTY_EJBCA_FORM_DATA,
        name: "TEST_EJBCA",
        url: "https://ejbca.example.com",
        caName: "ManagementCA",
        certificateProfileName: "ENDUSER",
        endEntityProfileName: "EMPTY",
        commonName: "cn",
      },
      clientCertExpiresAt: "2099-01-01T00:00:00Z",
      submitBtnText: "Save",
      onCancel: noop,
    };

    it("shows when the stored client certificate expires, and asks for its password only with a new one", async () => {
      let finishRead: (value: string) => void = noop;
      (readFileAsBase64 as jest.Mock).mockImplementationOnce(
        () =>
          new Promise<string>((resolve) => {
            finishRead = resolve;
          })
      );
      const onSubmit = jest.fn();
      const { user, container } = renderWithSetup(
        <EJBCAForm {...editProps} onSubmit={onSubmit} />
      );

      expect(screen.getByText(/expires on January 1, 2099/)).toBeVisible();
      expect(screen.queryByLabelText("Client certificate password")).toBeNull();

      await user.upload(getFileInput(container), p12File());
      await user.click(screen.getByRole("button", { name: "Save" }));
      expect(onSubmit).not.toHaveBeenCalled();

      finishRead("AQID");
      expect(
        await screen.findByLabelText("Client certificate password")
      ).toBeVisible();
    });

    it("says that the stored client certificate expired, when it did", () => {
      renderWithSetup(
        <EJBCAForm
          {...editProps}
          clientCertExpiresAt="2020-01-01T00:00:00Z"
          onSubmit={noop}
        />
      );
      expect(screen.getByText(/expired on January 1, 2020/)).toBeVisible();
    });

    it("saves without a new client certificate", async () => {
      const onSubmit = jest.fn();
      const { user } = renderWithSetup(
        <EJBCAForm {...editProps} onSubmit={onSubmit} />
      );

      await user.click(screen.getByRole("button", { name: "Save" }));

      await waitFor(() =>
        expect(onSubmit).toHaveBeenCalledWith(editProps.initialFormData)
      );
    });
  });
});
