import React, { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { AlertCircle, Terminal } from 'lucide-react';
import { Button } from '../ui/button';
import { Label } from '../ui/label';
import { Textarea } from '../ui/textarea';
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from '../ui/accordion';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../ui/select';
import {
  CurlImportError, CurlImportResult, HttpAgentFields, PROMPT_PLACEHOLDER, parseCurl, toHttpAgentFields,
} from '../../lib/curlImport';

interface CurlImportPanelProps {
  onImport: (fields: HttpAgentFields) => void;
  disabled?: boolean;
}

const shorten = (value: string) => (value.length > 60 ? value.slice(0, 60) + '…' : value);

const CurlImportPanel: React.FC<CurlImportPanelProps> = ({ onImport, disabled }) => {
  const { t } = useTranslation();
  const [command, setCommand] = useState('');
  const [chosenId, setChosenId] = useState<string | undefined>();

  const { result, error } = useMemo((): { result?: CurlImportResult; error?: CurlImportError } => {
    if (!command.trim()) return {};
    try {
      return { result: parseCurl(command) };
    } catch (e) {
      if (e instanceof CurlImportError) return { error: e };
      throw e;
    }
  }, [command]);

  const promptId = chosenId ?? result?.suggestedId;

  const handleCommandChange = (value: string) => {
    setCommand(value);
    setChosenId(undefined);
  };

  const handleImport = () => {
    if (!result) return;
    onImport(toHttpAgentFields(result, promptId));
    // The command usually contains credentials; don't keep it around.
    handleCommandChange('');
    toast.success(t('agentManagement.curlImport.success'));
  };

  return (
    <Accordion type="single" collapsible className="w-full">
      <AccordionItem value="curl-import" className="border-b-0">
        <AccordionTrigger className="px-1 hover:no-underline" disabled={disabled}>
          <div className="flex items-center gap-2">
            <Terminal className="w-4 h-4" />
            {t('agentManagement.curlImport.title')}
          </div>
        </AccordionTrigger>
        <AccordionContent>
          <div className="space-y-4 pt-4 px-1">
            <div className="space-y-2">
              <Label htmlFor="curl-command" className="text-xs text-gray-500">
                {t('agentManagement.curlImport.description')}
              </Label>
              <Textarea
                id="curl-command"
                value={command}
                onChange={(e) => handleCommandChange(e.target.value)}
                placeholder={"curl https://api.example.com/chat \\\n  -H 'Content-Type: application/json' \\\n  -d '{\"message\": \"Hello\"}'"}
                rows={6}
                className="w-full font-mono text-sm"
                spellCheck={false}
                autoComplete="off"
                disabled={disabled}
              />
              {error && (
                <div role="alert" className="text-xs text-red-500 flex items-start gap-1">
                  <AlertCircle className="w-3 h-3 mt-0.5 flex-shrink-0" />
                  {t(`agentManagement.curlImport.errors.${error.code}`, { detail: error.detail })}
                </div>
              )}
            </div>

            {result && !result.hasPrompt && result.candidates.length > 0 && (
              <div className="space-y-2">
                <Label htmlFor="curl-prompt-field" className="text-sm font-medium">
                  {t('agentManagement.curlImport.promptField')}
                </Label>
                <Select value={promptId ?? ''} onValueChange={setChosenId} disabled={disabled}>
                  <SelectTrigger id="curl-prompt-field">
                    <SelectValue placeholder={t('agentManagement.curlImport.promptFieldPlaceholder')} />
                  </SelectTrigger>
                  <SelectContent>
                    {result.candidates.map((candidate) => (
                      <SelectItem key={candidate.id} value={candidate.id}>
                        <span className="font-mono">{candidate.label || t('agentManagement.curlImport.wholeBody')}</span>
                        <span className="text-gray-500 ml-2">{shorten(candidate.value)}</span>
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}

            {result && (result.warnings.length > 0 || (!result.hasPrompt && !promptId)) && (
              <ul className="text-xs text-amber-600 space-y-1">
                {!result.hasPrompt && !promptId && <li>{t('agentManagement.curlImport.noPrompt', { placeholder: PROMPT_PLACEHOLDER })}</li>}
                {result.warnings.map(({ code, detail }) => (
                  <li key={`${code}-${detail}`} className="break-words">
                    {t(`agentManagement.curlImport.warnings.${code}`, { detail })}
                  </li>
                ))}
              </ul>
            )}

            <Button variant="secondary" size="sm" onClick={handleImport} disabled={disabled || !result}>
              {t('agentManagement.curlImport.apply')}
            </Button>
          </div>
        </AccordionContent>
      </AccordionItem>
    </Accordion>
  );
};

export default CurlImportPanel;
