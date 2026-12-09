import { describe, expect, it } from 'vitest';
import { uploadErrorMessage } from './profile';
import { validateCvFile } from '@/components/onboarding/CvUploadZone';

const apiError = (status: number, title: string) =>
  new Error(`API ${status}: {"type":"about:blank","title":"${title}","status":${status}}`);

describe('uploadErrorMessage', () => {
  it('asks for PDF or .docx when a Word file is locked or too old', () => {
    const m = uploadErrorMessage(apiError(422, 'unsupported_document'));
    expect(m.kind).toBe('error');
    expect(m.text).toBe(
      'We could not open that Word file. It may have a password or be very old. Save it as PDF or .docx and try again.'
    );
  });

  it('names Word files among the readable formats when text cannot be read', () => {
    const m = uploadErrorMessage(apiError(422, 'text_extraction_failed'));
    expect(m.text).toBe(
      'We could not read that file. Try a PDF, Word or text file with real text (not a photo or scan).'
    );
  });
});

describe('validateCvFile', () => {
  it.each(['cv.pdf', 'cv.doc', 'CV.DOC', 'cv.docx', 'cv.rtf', 'cv.txt'])('accepts %s', (name) => {
    expect(validateCvFile({ name, size: 100 })).toBeNull();
  });

  it('rejects other file types in plain words', () => {
    expect(validateCvFile({ name: 'cv.jpg', size: 100 })).toBe(
      'Use a PDF, Word (.doc, .docx), RTF or text file.'
    );
  });
});
