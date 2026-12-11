import { useEffect } from "react"
import { useForm, useWatch, type Resolver } from "react-hook-form"
import { standardSchemaResolver } from "@hookform/resolvers/standard-schema"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Form, FormControl, FormDescription, FormField, FormItem, FormLabel } from "@/components/ui/form"
import { Input } from "@/components/ui/input"
import { useCapabilities } from "@/hooks/use-capabilities"
import { useDialogSubmit } from "@/hooks/use-dialog-submit"
import { domainOf, ruleFormSchema, ruleInput } from "@/types/triage"
import type { RuleFormData, SenderKind, TriageRuleInput, TriageTarget } from "@/types/triage"

const selectClass =
  "h-9 w-full min-w-0 rounded-md border border-input bg-background px-3 text-sm shadow-xs outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"

const empty: RuleFormData = { senderKind: "address", sender: "", subject: "", copyTo: [], disposition: "keep" }

interface TriageRuleDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  // The mailbox's copy targets; keys of removed targets are dropped from
  // the initial values.
  targets: TriageTarget[]
  initial?: RuleFormData | null
  editing?: boolean
  // Gmail: explains that copies with Trash are proposed as archive.
  gmail?: boolean
  onSubmit: (input: TriageRuleInput) => Promise<unknown>
}

export function TriageRuleDialog({ open, onOpenChange, targets, initial, editing, gmail, onSubmit }: TriageRuleDialogProps) {
  const { t } = useTranslation()
  const { llm } = useCapabilities()
  const form = useForm<RuleFormData>({
    resolver: standardSchemaResolver(ruleFormSchema) as Resolver<RuleFormData>,
    defaultValues: empty,
  })

  useEffect(() => {
    if (!open) return
    const values = initial ?? empty
    form.reset({ ...values, copyTo: values.copyTo.filter((k) => targets.some((tgt) => tgt.key === k)) })
  }, [open, initial, targets, form])

  const handleSubmit = useDialogSubmit(onSubmit, onOpenChange)
  const [copyTo, disposition] = useWatch({ control: form.control, name: ["copyTo", "disposition"] })
  const gmailCopyTrash = gmail === true && copyTo.length > 0 && disposition === "trash"
  const translated = (message?: string) => (message ? t(message) : undefined)

  // Switching to a domain keeps the domain of the address typed so far.
  function changeKind(kind: SenderKind) {
    form.setValue("senderKind", kind)
    const sender = form.getValues("sender")
    if (kind === "domain" && sender.includes("@")) form.setValue("sender", domainOf(sender))
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{editing ? t("triage.rules.edit") : t("triage.rules.create")}</DialogTitle>
          <DialogDescription>{t("triage.rules.dialogHint")}</DialogDescription>
        </DialogHeader>
        <Form {...form}>
          <form className="space-y-4" onSubmit={form.handleSubmit((v) => handleSubmit(ruleInput(v)))} noValidate>
            <FormField control={form.control} name="senderKind" render={({ field }) => (
              <FormItem>
                <FormLabel>{t("triage.rules.fields.senderKind")}</FormLabel>
                <FormControl>
                  <select className={selectClass} value={field.value} onChange={(e) => changeKind(e.target.value as SenderKind)}>
                    <option value="address">{t("triage.rules.kind.address")}</option>
                    <option value="domain">{t("triage.rules.kind.domain")}</option>
                  </select>
                </FormControl>
              </FormItem>
            )} />
            <FormField control={form.control} name="sender" render={({ field, fieldState }) => (
              <FormItem>
                <FormLabel>{t("triage.rules.fields.sender")}</FormLabel>
                <FormControl><Input autoCapitalize="off" autoComplete="off" {...field} /></FormControl>
                <FieldError message={translated(fieldState.error?.message)} />
              </FormItem>
            )} />
            <FormField control={form.control} name="subject" render={({ field, fieldState }) => (
              <FormItem>
                <FormLabel>{t("triage.rules.fields.subject")}</FormLabel>
                <FormControl><Input autoComplete="off" {...field} /></FormControl>
                <FormDescription>{t("triage.rules.subjectHint")}</FormDescription>
                <FieldError message={translated(fieldState.error?.message)} />
              </FormItem>
            )} />
            <FormField control={form.control} name="copyTo" render={({ field }) => (
              <FormItem>
                <FormLabel>{t("triage.columns.copyTo")}</FormLabel>
                {targets.length === 0 ? (
                  <p className="text-sm text-muted-foreground">{t("triage.rules.noTargets")}</p>
                ) : (
                  <div className="flex flex-wrap gap-x-4 gap-y-1">
                    {targets.map((target) => (
                      <label key={target.key} className="flex items-center gap-2 text-sm">
                        <Checkbox
                          checked={field.value.includes(target.key)}
                          aria-label={t("triage.rules.copyToTarget", { label: target.label })}
                          onCheckedChange={(next) =>
                            field.onChange(next === true ? [...field.value, target.key] : field.value.filter((k) => k !== target.key))
                          }
                        />
                        <span className="break-words [overflow-wrap:anywhere]">{target.label}</span>
                      </label>
                    ))}
                  </div>
                )}
              </FormItem>
            )} />
            <FormField control={form.control} name="disposition" render={({ field }) => (
              <FormItem>
                <FormLabel>{t("triage.columns.action")}</FormLabel>
                <FormControl>
                  <select className={selectClass} value={field.value} onChange={(e) => field.onChange(e.target.value)}>
                    <option value="keep">{t("triage.disposition.keep")}</option>
                    <option value="archive">{t("triage.disposition.archive")}</option>
                    <option value="trash">{t("triage.disposition.trash")}</option>
                  </select>
                </FormControl>
                {llm && <FormDescription>{t("triage.rules.actionHint")}</FormDescription>}
                {gmailCopyTrash && <FormDescription>{t("triage.rules.gmailCopyTrash")}</FormDescription>}
              </FormItem>
            )} />
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>{t("common.cancel")}</Button>
              <Button type="submit" disabled={form.formState.isSubmitting}>{t("common.save")}</Button>
            </DialogFooter>
          </form>
        </Form>
      </DialogContent>
    </Dialog>
  )
}

function FieldError({ message }: { message?: string }) {
  if (!message) return null
  return <p role="alert" className="text-sm text-destructive">{message}</p>
}
