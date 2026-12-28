import { fireEvent, screen } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import { createCustomRenderer } from "test/test-utils";

import ScriptUploadModal from "./ScriptUploadModal";

const render = createCustomRenderer();

const dropFile = (container: HTMLElement, name: string) => {
  fireEvent.drop(
    container.querySelector(".file-uploader__wrapper") as HTMLElement,
    { dataTransfer: { files: [new File(["x"], name)] } }
  );
};

describe("ScriptUploadModal", () => {
  it("shows the shell interpreter hint for a script with an upper-case .SH extension", () => {
    const { container } = render(
      <ScriptUploadModal onExit={noop} onSubmit={noop} currentTeamId={1} />
    );

    dropFile(container, "RUN.SH");

    expect(screen.getByText("RUN.SH")).toBeInTheDocument();
    expect(
      screen.getByText(/script will run according to the interpreter/)
    ).toBeInTheDocument();
  });

  it("shows the Python shebang hint for a script with an upper-case .PY extension", () => {
    const { container } = render(
      <ScriptUploadModal onExit={noop} onSubmit={noop} currentTeamId={1} />
    );

    dropFile(container, "HELLO.PY");

    expect(screen.getByText("HELLO.PY")).toBeInTheDocument();
    expect(
      screen.getByText(/Python scripts must start with a python shebang/)
    ).toBeInTheDocument();
  });
});
