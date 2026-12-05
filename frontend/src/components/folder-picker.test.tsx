import { useState } from "react"
import { describe, expect, it } from "vitest"
import { render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { FolderPicker } from "@/components/folder-picker"
import type { FolderSelection, RemoteFolder } from "@/types/account"

const folders: RemoteFolder[] = [
  { name: "INBOX", delimiter: "/", specialUse: [], selectable: true },
  { name: "archive", delimiter: "/", specialUse: ["archive"], selectable: true, messages: 3 },
  { name: "archive/2025", delimiter: "/", specialUse: [], selectable: true },
  { name: "[Gmail]/Sent Mail", delimiter: "/", specialUse: ["sent"], selectable: true },
]

function Harness({ initial = [], list = folders }: { initial?: FolderSelection[]; list?: RemoteFolder[] }) {
  const [value, setValue] = useState<FolderSelection[]>(initial)
  return (
    <>
      <FolderPicker folders={list} value={value} onChange={setValue} />
      <pre data-testid="value">{JSON.stringify(value)}</pre>
    </>
  )
}

const value = () => JSON.parse(screen.getByTestId("value").textContent ?? "[]") as FolderSelection[]

describe("FolderPicker", () => {
  it("selects a folder and its subfolders", async () => {
    const user = userEvent.setup()
    render(<Harness />)

    await user.click(screen.getByRole("checkbox", { name: "archive" }))
    expect(value()).toEqual([{ name: "archive", includeSubfolders: false }])

    await user.click(screen.getByRole("switch", { name: "Include subfolders of archive" }))
    expect(value()).toEqual([{ name: "archive", includeSubfolders: true }])

    await user.click(screen.getByRole("checkbox", { name: "archive" }))
    expect(value()).toEqual([])
  })

  it("shows special-use badges and marks selected folders that no longer exist", () => {
    render(<Harness initial={[{ name: "old", includeSubfolders: false }]} />)
    expect(screen.getByText("Sent")).toBeInTheDocument()
    expect(screen.getByText("Archive")).toBeInTheDocument()
    expect(screen.getByRole("checkbox", { name: "old" })).toBeChecked()
    expect(screen.getByText("missing")).toBeInTheDocument()
  })

  it("lists the selection without a missing mark before folders are loaded", () => {
    render(<FolderPicker value={[{ name: "archive", includeSubfolders: true }]} onChange={() => {}} />)
    expect(screen.getByRole("checkbox", { name: "archive" })).toBeChecked()
    expect(screen.queryByText("missing")).not.toBeInTheDocument()
  })
})
