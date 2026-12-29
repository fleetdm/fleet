import { render, screen, fireEvent, act } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { noop } from "lodash";
import React, { useState } from "react";

import DropdownWrapper from "components/forms/fields/DropdownWrapper";

import Modal from "./Modal";

const clickBackground = async (background: Element | null) => {
  if (!background) throw new Error("Background element not found");
  const user = userEvent.setup({ advanceTimers: jest.advanceTimersByTime });
  await user.pointer([
    { keys: "[MouseLeft>]", target: background },
    { keys: "[/MouseLeft]", target: background },
  ]);
};

describe("Modal", () => {
  beforeEach(() => jest.useFakeTimers());
  afterEach(() => jest.useRealTimers());

  it("renders title", () => {
    render(
      <Modal title="Foobar" onExit={noop}>
        <div>test</div>
      </Modal>
    );

    expect(screen.getByText("Foobar")).toBeVisible();
  });

  it("calls onExit from the close button, which screen readers announce as 'Close'", () => {
    const onExit = jest.fn();
    render(
      <Modal title="Test" onExit={onExit}>
        <div>content</div>
      </Modal>
    );

    fireEvent.click(screen.getByRole("button", { name: "Close dialog" }));
    act(() => jest.runAllTimers());
    expect(onExit).toHaveBeenCalledTimes(1);
  });

  it("calls onExit when clicking the background overlay", async () => {
    const onExit = jest.fn();
    const { container } = render(
      <Modal title="Test" onExit={onExit}>
        <div>content</div>
      </Modal>
    );

    const background = container.querySelector(".modal__background");
    await clickBackground(background);
    act(() => jest.runAllTimers());
    expect(onExit).toHaveBeenCalledTimes(1);
  });

  it("does not call onExit when clicking inside the modal container", () => {
    const onExit = jest.fn();
    const { container } = render(
      <Modal title="Test" onExit={onExit}>
        <div>content</div>
      </Modal>
    );

    // Simulate drag that starts inside the container and releases on the background.
    // The container stops mouseDown propagation so isDownOnBackgroundRef stays false,
    // meaning the background's mouseUp handler must not fire onExit.
    fireEvent.mouseDown(screen.getByText("content"));
    const background = container.querySelector(".modal__background");
    if (!background) throw new Error("Background element not found");
    fireEvent.mouseUp(background);
    expect(onExit).not.toHaveBeenCalled();
  });

  it("does not call onExit when clicking the background if a form inside has been interacted with", async () => {
    const onExit = jest.fn();
    const { container } = render(
      <Modal title="Test" onExit={onExit}>
        <form>
          <input type="text" />
        </form>
      </Modal>
    );

    const input = screen.getByRole("textbox");
    fireEvent.input(input, { target: { value: "hello" } });

    const background = container.querySelector(".modal__background");
    await clickBackground(background);
    act(() => jest.runAllTimers());
    expect(onExit).not.toHaveBeenCalled();
  });

  it("does not call onExit when clicking the background if a text input outside a form has been interacted with", async () => {
    const onExit = jest.fn();
    const { container } = render(
      <Modal title="Test" onExit={onExit}>
        <div>
          <input type="text" />
        </div>
      </Modal>
    );

    const input = screen.getByRole("textbox");
    fireEvent.input(input, { target: { value: "hello" } });

    const background = container.querySelector(".modal__background");
    await clickBackground(background);
    act(() => jest.runAllTimers());
    expect(onExit).not.toHaveBeenCalled();
  });

  it("does not call onExit when clicking the background if a checkbox has been checked", async () => {
    const onExit = jest.fn();
    const { container } = render(
      <Modal title="Test" onExit={onExit}>
        <div>
          <input type="checkbox" />
        </div>
      </Modal>
    );

    const checkbox = screen.getByRole("checkbox");
    fireEvent.click(checkbox);

    const background = container.querySelector(".modal__background");
    await clickBackground(background);
    act(() => jest.runAllTimers());
    expect(onExit).not.toHaveBeenCalled();
  });

  it("does not call onExit when clicking the background if a toggle has been clicked", async () => {
    const onExit = jest.fn();
    const { container } = render(
      <Modal title="Test" onExit={onExit}>
        <div>
          <button type="button" role="switch" aria-checked={false}>
            Toggle
          </button>
        </div>
      </Modal>
    );

    const toggle = screen.getByRole("switch");
    fireEvent.click(toggle);

    const background = container.querySelector(".modal__background");
    await clickBackground(background);
    act(() => jest.runAllTimers());
    expect(onExit).not.toHaveBeenCalled();
  });

  it("calls onExit when clicking the background if a form inside has not been interacted with", async () => {
    const onExit = jest.fn();
    const { container } = render(
      <Modal title="Test" onExit={onExit}>
        <form>
          <input type="text" />
        </form>
      </Modal>
    );

    const background = container.querySelector(".modal__background");
    await clickBackground(background);
    act(() => jest.runAllTimers());
    expect(onExit).toHaveBeenCalledTimes(1);
  });

  it("does not call onExit when a backdrop mousedown is interrupted by the window losing focus", () => {
    const onExit = jest.fn();
    const { container } = render(
      <Modal title="Test" onExit={onExit}>
        <div>content</div>
      </Modal>
    );

    const background = container.querySelector(".modal__background");
    if (!background) throw new Error("Background element not found");

    // User presses down on the backdrop then the window loses focus (tab switch /
    // app switch) before releasing — mouseup never fires on the page.
    fireEvent.mouseDown(background);
    fireEvent.blur(window);
    // On return, the stale mousedown state must not close the modal.
    fireEvent.mouseUp(background);
    act(() => jest.runAllTimers());

    expect(onExit).not.toHaveBeenCalled();
  });

  it("does not call onExit when clicking the background if disableClosingModal is true", async () => {
    const onExit = jest.fn();
    const { container } = render(
      <Modal title="Test" onExit={onExit} disableClosingModal>
        <div>content</div>
      </Modal>
    );

    const background = container.querySelector(".modal__background");
    await clickBackground(background);
    act(() => jest.runAllTimers());
    expect(onExit).not.toHaveBeenCalled();
  });

  it("closes on Enter when the dialog container has focus and no onEnter is wired", () => {
    const onExit = jest.fn();
    render(
      <Modal title="Add hosts" onExit={onExit}>
        <input type="text" aria-label="inside" />
      </Modal>
    );

    // Dialog container is focused on open.
    fireEvent.keyDown(document, { code: "Enter" });
    jest.advanceTimersByTime(200);
    expect(onExit).toHaveBeenCalledTimes(1);
  });

  it("does not close on Enter when focus has moved into an input", () => {
    const onExit = jest.fn();
    render(
      <Modal title="Add hosts" onExit={onExit}>
        <input type="text" aria-label="inside" />
      </Modal>
    );

    screen.getByLabelText("inside").focus();
    fireEvent.keyDown(document, { code: "Enter" });
    jest.advanceTimersByTime(200);
    expect(onExit).not.toHaveBeenCalled();
  });

  it("does not close on Enter when disableClosingModal is set", () => {
    const onExit = jest.fn();
    render(
      <Modal title="Locked" onExit={onExit} disableClosingModal>
        <div>content</div>
      </Modal>
    );

    fireEvent.keyDown(document, { code: "Enter" });
    jest.advanceTimersByTime(200);
    expect(onExit).not.toHaveBeenCalled();
  });

  it("fires onExit exactly once when Enter presses the autofocused close button under isContentDisabled", async () => {
    const onExit = jest.fn();
    const user = userEvent.setup({ advanceTimers: jest.advanceTimersByTime });
    render(
      <Modal title="Submitting" onExit={onExit} isContentDisabled>
        <div>content</div>
      </Modal>
    );

    // Close button autofocuses under isContentDisabled.
    expect(screen.getByTestId("close-icon").closest("button")).toHaveFocus();
    await user.keyboard("{Enter}");
    jest.advanceTimersByTime(200);

    // Native button activation runs onClick → handleClose, the doc-level
    // Enter fallback is skipped (focus is on the close button, not the
    // container), and isClosingRef guards any re-entry inside the animation
    // window. Net: one onExit.
    expect(onExit).toHaveBeenCalledTimes(1);
  });

  it("ignores Enter while hidden and handles it once shown", () => {
    const onEnter = jest.fn();
    const { rerender } = render(
      <Modal title="Test" onExit={noop} onEnter={onEnter} isHidden>
        <div>content</div>
      </Modal>
    );

    fireEvent.keyDown(document, { code: "Enter" });
    expect(onEnter).not.toHaveBeenCalled();

    rerender(
      <Modal title="Test" onExit={noop} onEnter={onEnter} isHidden={false}>
        <div>content</div>
      </Modal>
    );

    fireEvent.keyDown(document, { code: "Enter" });
    expect(onEnter).toHaveBeenCalledTimes(1);
  });

  it("ignores Enter that a child control already handled", async () => {
    const onEnter = jest.fn();
    const user = userEvent.setup({ advanceTimers: jest.advanceTimersByTime });
    render(
      <Modal title="Test" onExit={noop} onEnter={onEnter}>
        <input
          aria-label="picker"
          onKeyDown={(e) => {
            if (e.key === "Enter") e.preventDefault();
          }}
        />
        <input aria-label="plain" />
      </Modal>
    );

    await user.click(screen.getByLabelText("picker"));
    await user.keyboard("{Enter}");
    expect(onEnter).not.toHaveBeenCalled();

    await user.click(screen.getByLabelText("plain"));
    await user.keyboard("{Enter}");
    expect(onEnter).toHaveBeenCalledTimes(1);
  });

  it("ignores auto-repeated Enter keydowns", () => {
    const onEnter = jest.fn();
    render(
      <Modal title="Test" onExit={noop} onEnter={onEnter}>
        <div>content</div>
      </Modal>
    );

    fireEvent.keyDown(document, { code: "Enter", repeat: true });
    expect(onEnter).not.toHaveBeenCalled();
  });

  it("ignores Escape while hidden and closes once shown", () => {
    const onExit = jest.fn();
    const { rerender } = render(
      <Modal title="Test" onExit={onExit} isHidden>
        <div>content</div>
      </Modal>
    );

    fireEvent.keyDown(document, { key: "Escape" });
    act(() => jest.runAllTimers());
    expect(onExit).not.toHaveBeenCalled();

    rerender(
      <Modal title="Test" onExit={onExit} isHidden={false}>
        <div>content</div>
      </Modal>
    );

    fireEvent.keyDown(document, { key: "Escape" });
    act(() => jest.runAllTimers());
    expect(onExit).toHaveBeenCalledTimes(1);
  });

  describe("Escape with a dropdown", () => {
    const options = [
      { label: "Option 1", value: "option1" },
      { label: "Option 2", value: "option2" },
    ];
    const renderDropdownModal = (onExit: () => void) =>
      render(
        <Modal title="Test" onExit={onExit}>
          <DropdownWrapper
            options={options}
            value="option1"
            onChange={noop}
            name="picker"
            label="Picker"
          />
        </Modal>
      );

    it("closes only the menu when the menu is open", async () => {
      const onExit = jest.fn();
      const user = userEvent.setup({ advanceTimers: jest.advanceTimersByTime });
      renderDropdownModal(onExit);

      await user.click(screen.getByRole("combobox"));
      expect(screen.getByText("Option 2")).toBeInTheDocument();

      await user.keyboard("{Escape}");
      act(() => jest.runAllTimers());

      expect(screen.queryByText("Option 2")).not.toBeInTheDocument();
      expect(onExit).not.toHaveBeenCalled();
    });

    it("closes the modal when the menu is closed and the dropdown has focus", async () => {
      const onExit = jest.fn();
      const user = userEvent.setup({ advanceTimers: jest.advanceTimersByTime });
      renderDropdownModal(onExit);

      screen.getByRole("combobox").focus();
      await user.keyboard("{Escape}");
      act(() => jest.runAllTimers());

      expect(onExit).toHaveBeenCalledTimes(1);
    });
  });

  it("stays open when a child stops Escape propagation", () => {
    const onExit = jest.fn();
    render(
      <Modal title="Test" onExit={onExit}>
        <input aria-label="child" />
      </Modal>
    );
    const input = screen.getByLabelText("child");
    input.addEventListener("keydown", (e) => {
      if (e.key === "Escape") e.stopPropagation();
    });

    fireEvent.keyDown(input, { key: "Escape" });
    act(() => jest.runAllTimers());

    expect(onExit).not.toHaveBeenCalled();
  });

  it("reads the open menu state before a child closes its menu on Escape", () => {
    const onExit = jest.fn();
    render(
      <Modal title="Test" onExit={onExit}>
        <input
          role="combobox"
          aria-controls="menu"
          aria-label="child"
          aria-expanded="true"
        />
      </Modal>
    );
    const input = screen.getByLabelText("child");
    input.addEventListener("keydown", (e) => {
      if (e.key === "Escape") input.setAttribute("aria-expanded", "false");
    });

    fireEvent.keyDown(input, { key: "Escape" });
    act(() => jest.runAllTimers());

    expect(onExit).not.toHaveBeenCalled();
  });

  it("closes on Escape when an expanded control outside the modal has focus", () => {
    const onExit = jest.fn();
    render(
      <>
        <button type="button" aria-expanded="true">
          Details
        </button>
        <Modal title="Test" onExit={onExit}>
          <div>content</div>
        </Modal>
      </>
    );

    fireEvent.keyDown(screen.getByRole("button", { name: "Details" }), {
      key: "Escape",
    });
    act(() => jest.runAllTimers());

    expect(onExit).toHaveBeenCalledTimes(1);
  });

  it("lets a focused button handle Enter instead of calling onEnter", async () => {
    const onEnter = jest.fn();
    const onClick = jest.fn();
    render(
      <Modal title="Test" onExit={noop} onEnter={onEnter}>
        <button type="button" onClick={onClick}>
          Cancel
        </button>
      </Modal>
    );

    const user = userEvent.setup({ advanceTimers: jest.advanceTimersByTime });
    screen.getByRole("button", { name: "Cancel" }).focus();
    await user.keyboard("{Enter}");

    expect(onEnter).not.toHaveBeenCalled();
    expect(onClick).toHaveBeenCalledTimes(1);
  });

  it("calls onEnter when focus is still on a button outside the modal", async () => {
    const onEnter = jest.fn();
    const onOpenerClick = jest.fn();
    render(
      <>
        <button type="button" onClick={onOpenerClick}>
          Opener
        </button>
        <Modal title="Test" onExit={noop} onEnter={onEnter}>
          <div>content</div>
        </Modal>
      </>
    );

    const user = userEvent.setup({ advanceTimers: jest.advanceTimersByTime });
    screen.getByRole("button", { name: "Opener" }).focus();
    await user.keyboard("{Enter}");

    expect(onEnter).toHaveBeenCalledTimes(1);
    expect(onOpenerClick).not.toHaveBeenCalled();
  });

  describe("page scroll lock", () => {
    const PAGE_SCROLLBAR_WIDTH = 15;
    let clientWidthSpy: jest.SpyInstance;

    const getBodyPaddingRight = () => document.body.style.paddingRight;

    beforeEach(() => {
      clientWidthSpy = jest
        .spyOn(document.documentElement, "clientWidth", "get")
        .mockReturnValue(window.innerWidth - PAGE_SCROLLBAR_WIDTH);
    });
    afterEach(() => clientWidthSpy.mockRestore());

    it("locks page scroll and pads the page by its scrollbar's width until the modal closes", () => {
      const ClosableModal = () => {
        const [isOpen, setIsOpen] = useState(true);
        return isOpen ? (
          <Modal title="Test" onExit={() => setIsOpen(false)}>
            <div>content</div>
          </Modal>
        ) : null;
      };
      render(<ClosableModal />);

      expect(document.body).toHaveClass("modal-open");
      expect(getBodyPaddingRight()).toBe(`${PAGE_SCROLLBAR_WIDTH}px`);

      fireEvent.keyDown(document, { key: "Escape" });
      act(() => jest.runAllTimers());

      expect(screen.queryByText("content")).not.toBeInTheDocument();
      expect(document.body).not.toHaveClass("modal-open");
      expect(getBodyPaddingRight()).toBe("");
    });

    it("adds no padding when the page has no scrollbar", () => {
      clientWidthSpy.mockReturnValue(window.innerWidth);
      render(
        <Modal title="Test" onExit={noop}>
          <div>content</div>
        </Modal>
      );

      expect(document.body).toHaveClass("modal-open");
      expect(getBodyPaddingRight()).toBe("0px");
    });

    it("keeps the first modal's padding while a second modal is stacked on it", () => {
      const firstModal = render(
        <Modal title="First" onExit={noop}>
          <div>first</div>
        </Modal>
      );
      // The first modal already hid the page scrollbar.
      clientWidthSpy.mockReturnValue(window.innerWidth);
      const secondModal = render(
        <Modal title="Second" onExit={noop}>
          <div>second</div>
        </Modal>
      );
      expect(getBodyPaddingRight()).toBe(`${PAGE_SCROLLBAR_WIDTH}px`);

      secondModal.unmount();
      expect(document.body).toHaveClass("modal-open");
      expect(getBodyPaddingRight()).toBe(`${PAGE_SCROLLBAR_WIDTH}px`);

      firstModal.unmount();
      expect(document.body).not.toHaveClass("modal-open");
      expect(getBodyPaddingRight()).toBe("");
    });
  });

  describe("focus trap", () => {
    it("sets role=dialog and aria-modal=true for assistive tech", () => {
      render(
        <Modal title="Accessible" onExit={noop}>
          <div>content</div>
        </Modal>
      );

      const dialog = screen.getByRole("dialog", { name: "Accessible" });
      expect(dialog).toHaveAttribute("aria-modal", "true");
    });

    it("gives JSX titles an accessible name via aria-labelledby", () => {
      render(
        <Modal title={<em>Fancy title</em>} onExit={noop}>
          <div>content</div>
        </Modal>
      );

      expect(
        screen.getByRole("dialog", { name: "Fancy title" })
      ).toBeInTheDocument();
    });

    it("focuses the dialog container on open so Enter stays with onEnter", () => {
      render(
        <Modal title="Focus" onExit={noop}>
          <input type="text" aria-label="first-input" />
        </Modal>
      );

      // Landing on the Close button would let native Enter activation close
      // the dialog before the document-level onEnter listener could run.
      expect(screen.getByRole("dialog", { name: "Focus" })).toHaveFocus();
    });

    it("gives the header Close button an accessible name for SR users", () => {
      render(
        <Modal title="Focus" onExit={noop}>
          <input type="text" aria-label="first-input" />
        </Modal>
      );

      expect(
        screen.getByRole("button", { name: "Close dialog" })
      ).toBeInTheDocument();
    });

    it("restores focus to the trigger element when the modal unmounts", () => {
      const trigger = document.createElement("button");
      trigger.textContent = "open";
      document.body.appendChild(trigger);
      trigger.focus();

      const { unmount } = render(
        <Modal title="Focus restore" onExit={noop}>
          <input type="text" aria-label="inside" />
        </Modal>
      );

      unmount();

      expect(trigger).toHaveFocus();
      document.body.removeChild(trigger);
    });

    it("traps Tab from the last focusable back to the first", () => {
      render(
        <Modal title="Trap" onExit={noop}>
          <input type="text" aria-label="only-input" />
        </Modal>
      );

      const closeButton = screen.getByTestId("close-icon").closest("button");
      const input = screen.getByLabelText("only-input");

      input.focus();
      fireEvent.keyDown(document, { key: "Tab" });
      expect(closeButton).toHaveFocus();
    });

    it("traps Shift+Tab from the first focusable back to the last", () => {
      render(
        <Modal title="Trap" onExit={noop}>
          <input type="text" aria-label="only-input" />
        </Modal>
      );

      const closeButton = screen.getByTestId("close-icon").closest("button");
      const input = screen.getByLabelText("only-input");

      closeButton?.focus();
      fireEvent.keyDown(document, { key: "Tab", shiftKey: true });
      expect(input).toHaveFocus();
    });

    it("pulls focus back into the modal when Tab is pressed from outside", () => {
      const outside = document.createElement("button");
      outside.textContent = "outside";
      document.body.appendChild(outside);

      render(
        <Modal title="Trap" onExit={noop}>
          <input type="text" aria-label="inside" />
        </Modal>
      );

      outside.focus();
      fireEvent.keyDown(document, { key: "Tab" });
      const closeButton = screen.getByTestId("close-icon").closest("button");
      expect(closeButton).toHaveFocus();
      document.body.removeChild(outside);
    });

    it("treats focus on the dialog container as a backward boundary for Shift+Tab", () => {
      const outside = document.createElement("button");
      outside.textContent = "outside";
      document.body.appendChild(outside);
      outside.focus();

      const { container } = render(
        <Modal title="Trap" onExit={noop}>
          <input type="text" aria-label="inside" />
        </Modal>
      );
      const dialog = container.querySelector<HTMLElement>('[role="dialog"]');
      const input = screen.getByLabelText("inside");
      dialog?.focus();

      fireEvent.keyDown(document, { key: "Tab", shiftKey: true });
      expect(input).toHaveFocus();
      document.body.removeChild(outside);
    });

    it("skips trailing controls with tabIndex=-1 when wrapping Tab", () => {
      render(
        <Modal title="Trap" onExit={noop}>
          <input type="text" aria-label="real-input" />
          <button type="button" tabIndex={-1}>
            skipped-trailing
          </button>
        </Modal>
      );

      const realInput = screen.getByLabelText("real-input");
      realInput.focus();
      fireEvent.keyDown(document, { key: "Tab" });

      // Must wrap to the close button, not land on the tabIndex=-1 button.
      expect(screen.getByTestId("close-icon").closest("button")).toHaveFocus();
    });

    it("skips controls inside display:none ancestors when choosing boundaries", () => {
      render(
        <Modal title="Trap" onExit={noop}>
          <input type="text" aria-label="real-input" />
          <div style={{ display: "none" }}>
            <input type="text" aria-label="hidden-input" />
          </div>
        </Modal>
      );

      const closeButton = screen.getByTestId("close-icon").closest("button");
      closeButton?.focus();
      fireEvent.keyDown(document, { key: "Tab", shiftKey: true });

      // Must land on the real input, not the display:none one.
      expect(screen.getByLabelText("real-input")).toHaveFocus();
    });

    it("does not steal focus from an autofocused child on open", () => {
      const AutoFocusInput = () => {
        const ref = React.useRef<HTMLInputElement>(null);
        React.useEffect(() => {
          ref.current?.focus();
        }, []);
        return <input ref={ref} type="text" aria-label="auto" />;
      };
      render(
        <Modal title="AutoFocus" onExit={noop}>
          <AutoFocusInput />
        </Modal>
      );
      expect(screen.getByLabelText("auto")).toHaveFocus();
    });

    it("restores focus to the opener even when a child autofocuses on mount", () => {
      const trigger = document.createElement("button");
      trigger.textContent = "open";
      document.body.appendChild(trigger);
      trigger.focus();

      const AutoFocusInput = () => {
        const ref = React.useRef<HTMLInputElement>(null);
        React.useEffect(() => {
          ref.current?.focus();
        }, []);
        return <input ref={ref} type="text" aria-label="auto" />;
      };
      const { unmount } = render(
        <Modal title="Restore" onExit={noop}>
          <AutoFocusInput />
        </Modal>
      );
      unmount();

      expect(trigger).toHaveFocus();
      document.body.removeChild(trigger);
    });

    it("moves focus into a dialog that transitions from hidden to visible", () => {
      const Stacked = () => {
        const [showSecond, setShowSecond] = useState(false);
        return (
          <>
            <Modal title="First" isHidden={showSecond} onExit={noop}>
              <button type="button" onClick={() => setShowSecond(true)}>
                open-second
              </button>
            </Modal>
            {showSecond && (
              <Modal title="Second" onExit={noop}>
                <input type="text" aria-label="second-input" />
              </Modal>
            )}
          </>
        );
      };
      render(<Stacked />);

      fireEvent.click(screen.getByText("open-second"));

      expect(screen.getByRole("dialog", { name: "Second" })).toHaveFocus();
    });

    it("yields Tab handling to a higher modal dialog above it", () => {
      render(
        <Modal title="Lower" onExit={noop}>
          <input type="text" aria-label="lower-input" />
        </Modal>
      );

      // Simulate a higher aria-modal dialog (e.g. cmdk / Radix) opening above.
      // Its root sets role="dialog" and aria-modal="true" but doesn't join
      // Fleet Modal's focusTrapStack.
      const palette = document.createElement("div");
      palette.setAttribute("role", "dialog");
      palette.setAttribute("aria-modal", "true");
      const paletteInput = document.createElement("input");
      palette.appendChild(paletteInput);
      document.body.appendChild(palette);
      paletteInput.focus();

      fireEvent.keyDown(document, { key: "Tab" });

      // Focus must stay in the palette; the modal below must not pull it back.
      expect(paletteInput).toHaveFocus();
      document.body.removeChild(palette);
    });

    it("yields Tab to a higher dialog even when the modal has no focusables", () => {
      // FileProgressModal-style: no children, disableClosingModal hides the
      // header's close button too. Cmd+K opening a palette above it must not
      // get its Tab blocked by this trap's empty-focusables fallback.
      render(
        <Modal title="Progress" onExit={noop} disableClosingModal>
          <></>
        </Modal>
      );

      const palette = document.createElement("div");
      palette.setAttribute("role", "dialog");
      palette.setAttribute("aria-modal", "true");
      const paletteInput = document.createElement("input");
      palette.appendChild(paletteInput);
      document.body.appendChild(palette);
      paletteInput.focus();

      fireEvent.keyDown(document, { key: "Tab" });

      expect(paletteInput).toHaveFocus();
      document.body.removeChild(palette);
    });

    it("yields Tab handling to a portaled listbox opened from inside the modal", () => {
      // react-select-based menus (ActionsDropdown, DropdownWrapper) portal
      // their options to document.body. An option with focus is outside the
      // modal container but belongs to a menu spawned from inside it — the
      // trap must not pull focus back to the modal's first control.
      render(
        <Modal title="With dropdown" onExit={noop}>
          <input type="text" aria-label="modal-input" />
        </Modal>
      );

      const listbox = document.createElement("div");
      listbox.setAttribute("role", "listbox");
      const option = document.createElement("div");
      option.setAttribute("role", "option");
      option.tabIndex = 0;
      listbox.appendChild(option);
      document.body.appendChild(listbox);
      option.focus();

      fireEvent.keyDown(document, { key: "Tab" });

      expect(option).toHaveFocus();
      document.body.removeChild(listbox);
    });

    it("skips controls inside a disabled fieldset when choosing boundaries", () => {
      render(
        <Modal title="Trap" onExit={noop}>
          <input type="text" aria-label="real-input" />
          <fieldset disabled>
            <input type="text" aria-label="fieldset-input" />
          </fieldset>
        </Modal>
      );

      const realInput = screen.getByLabelText("real-input");
      realInput.focus();
      fireEvent.keyDown(document, { key: "Tab" });

      // Must wrap to the close button, not the disabled-fieldset input.
      expect(screen.getByTestId("close-icon").closest("button")).toHaveFocus();
    });

    it("skips disabled buttons that carry an explicit tabIndex when wrapping Tab", () => {
      render(
        <Modal title="Trap" onExit={noop}>
          <input type="text" aria-label="real-input" />
          <button type="button" disabled tabIndex={0}>
            disabled-explicit-tabindex
          </button>
        </Modal>
      );

      const realInput = screen.getByLabelText("real-input");
      realInput.focus();
      fireEvent.keyDown(document, { key: "Tab" });

      expect(screen.getByTestId("close-icon").closest("button")).toHaveFocus();
    });

    it("lets native Tab handle a tabIndex=-1 descendant so Chrome's scrollable-div focus and SR headings don't cycle back", () => {
      // The trap must NOT preventDefault on Tab from a non-focusable
      // descendant: Chrome auto-focuses scrollable divs for keyboard
      // scrolling, and intercepting Tab trapped focus in a loop between the
      // close button and the scrollable content (ScriptDetailsModal). The
      // outside-container branch catches any accidental escape.
      const { container: root } = render(
        <Modal title="Trap" onExit={noop}>
          <h2 tabIndex={-1} aria-label="announce">
            announce
          </h2>
          <input type="text" aria-label="real-input" />
        </Modal>
      );

      const heading = screen.getByLabelText("announce");
      heading.focus();
      fireEvent.keyDown(document, { key: "Tab" });

      // Trap must not preventDefault here; it lets native Tab advance.
      // In jsdom, native Tab is a no-op, so focus stays on the heading;
      // the key assertion is that focus hasn't been yanked elsewhere by
      // the trap and the dialog still contains it.
      const dialog = root.querySelector('[role="dialog"]');
      expect(heading).toHaveFocus();
      expect(dialog?.contains(document.activeElement)).toBe(true);
    });

    it("focuses plain-text content under isContentDisabled + disableClosingModal (no close button)", () => {
      render(
        <Modal
          title="Disabled"
          onExit={noop}
          isContentDisabled
          disableClosingModal
        >
          plain text with no focusable children
        </Modal>
      );

      // No close button, no focusables: the dialog container itself takes
      // focus so screen-reader users land inside the dialog.
      expect(screen.getByRole("dialog", { name: "Disabled" })).toHaveFocus();
    });

    it("restores focus to a trigger inside a lower dialog when a stacked preview closes", () => {
      // Mirrors AutomationsModal's "Preview calendar event" flow: the preview
      // opens stacked on top (not isHidden), so closing it must restore focus
      // to the Preview button inside the lower dialog.
      const Stacked = ({ showPreview }: { showPreview: boolean }) => (
        <>
          <Modal title="Lower" onExit={noop}>
            <button type="button" aria-label="preview-trigger">
              open preview
            </button>
          </Modal>
          {showPreview && (
            <Modal title="Preview" onExit={noop}>
              <input type="text" aria-label="preview-input" />
            </Modal>
          )}
        </>
      );

      const { rerender } = render(<Stacked showPreview={false} />);
      const trigger = screen.getByLabelText("preview-trigger");
      trigger.focus();

      rerender(<Stacked showPreview />);

      rerender(<Stacked showPreview={false} />);
      // Preview was visible (not hidden), so its unmount restores focus to
      // the trigger it captured: the Preview button inside the lower dialog.
      expect(trigger).toHaveFocus();
    });

    it("does not restore focus to the opener when an inactive hidden sibling unmounts", () => {
      const trigger = document.createElement("button");
      trigger.textContent = "open";
      document.body.appendChild(trigger);
      trigger.focus();

      const ScriptModalGroup = ({ showHidden }: { showHidden: boolean }) => (
        <>
          <Modal title="Visible" onExit={noop}>
            <input type="text" aria-label="visible-input" />
          </Modal>
          {showHidden && (
            <Modal title="Hidden" onExit={noop} isHidden>
              <input type="text" aria-label="hidden-input" />
            </Modal>
          )}
        </>
      );

      const { rerender } = render(<ScriptModalGroup showHidden />);
      // Simulate the user tabbing to the visible dialog's input.
      const visibleInput = screen.getByLabelText("visible-input");
      visibleInput.focus();
      expect(visibleInput).toHaveFocus();

      // Hidden sibling unmounts: must NOT restore focus to the opener,
      // which would pull focus off the still-mounted visible dialog.
      rerender(<ScriptModalGroup showHidden={false} />);
      expect(visibleInput).toHaveFocus();
      expect(trigger).not.toHaveFocus();

      document.body.removeChild(trigger);
    });

    it("only the topmost of two stacked modals handles Enter", () => {
      const lowerOnEnter = jest.fn();
      const upperOnEnter = jest.fn();
      render(
        <>
          <Modal title="Lower" onExit={noop} onEnter={lowerOnEnter}>
            <input type="text" aria-label="lower-input" />
          </Modal>
          <Modal title="Upper" onExit={noop} onEnter={upperOnEnter}>
            <input type="text" aria-label="upper-input" />
          </Modal>
        </>
      );

      fireEvent.keyDown(document, { code: "Enter" });
      jest.advanceTimersByTime(200);

      // Lower's listener would otherwise fire first and preventDefault,
      // starving the upper's onEnter.
      expect(upperOnEnter).toHaveBeenCalledTimes(1);
      expect(lowerOnEnter).not.toHaveBeenCalled();
    });

    it("only the topmost of two stacked modals handles Tab", () => {
      render(
        <>
          <Modal title="Lower" onExit={noop}>
            <input type="text" aria-label="lower-input" />
          </Modal>
          <Modal title="Upper" onExit={noop}>
            <input type="text" aria-label="upper-input" />
          </Modal>
        </>
      );

      const upperInput = screen.getByLabelText("upper-input");
      upperInput.focus();
      fireEvent.keyDown(document, { key: "Tab" });

      // Upper is topmost; Tab from its last focusable (the input) wraps back
      // to its first focusable (its own close button), not the lower modal.
      const upperCloseButton = screen
        .getAllByTestId("close-icon")[1]
        .closest("button");
      expect(upperCloseButton).toHaveFocus();
    });
  });
});
