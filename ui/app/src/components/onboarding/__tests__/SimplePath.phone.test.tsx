import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { readPhone } from '@/onboarding/phone';
import { EMPTY_SIMPLE_ANSWERS, type SimpleAnswers } from '@/onboarding/simplePath';
import { SimplePath } from '../SimplePath';

type Reader = typeof readPhone;

// The visitor is in Germany; the number plans arrive when a test says so.
const plans = vi.hoisted(() => ({ ready: true, answers: [] as boolean[], asked: 0 }));
vi.mock('@/utils/visitorCountry', () => ({ useVisitorCountry: () => 'DE' }));
vi.mock('@/onboarding/usePhoneReader', () => ({
  usePhoneReader: () => {
    const [read, setRead] = useState<Reader | null>(() => (plans.ready ? readPhone : null));
    return {
      read,
      load: async () => {
        plans.asked++;
        if (!plans.answers.shift()) return null;
        setRead(() => readPhone);
        return readPhone;
      },
    };
  },
}));

const onFinish = vi.fn<(a: SimpleAnswers) => void>();

beforeEach(() => {
  onFinish.mockReset();
  Object.assign(plans, { ready: true, answers: [], asked: 0 });
});

/** Straight to the phone question. */
async function phoneStep(number: string) {
  render(
    <SimplePath
      initial={{ ...EMPTY_SIMPLE_ANSWERS, occupations: ['Cook'], years: 'gt5', country: 'DE' }}
      onFinish={onFinish}
    />
  );
  fireEvent.click(screen.getByTestId('simple-next'));
  fireEvent.click(screen.getByRole('button', { name: /More than 5 years/ }));
  fireEvent.click(screen.getByTestId('simple-next'));
  fireEvent.click(screen.getByTestId('simple-skip'));
  fireEvent.click(screen.getByTestId('simple-skip'));
  fireEvent.change(screen.getByLabelText('Phone number'), { target: { value: number } });
}
const finish = () => fireEvent.click(screen.getByTestId('simple-finish'));
const sent = () => onFinish.mock.calls[0]![0];

describe('the phone question', () => {
  it('never finishes with a local number it has not shown in full', async () => {
    Object.assign(plans, { ready: false, answers: [true] });
    await phoneStep('0171 2345678');
    expect(screen.getByTestId('full-phone')).toBeEmptyDOMElement();
    finish();
    await waitFor(() =>
      expect(screen.getByTestId('full-phone')).toHaveTextContent('+49 171 2345678 (Germany)')
    );
    expect(screen.getByTestId('simple-error')).toHaveTextContent('Check the full number');
    expect(onFinish).not.toHaveBeenCalled();
    finish();
    expect(sent()).toMatchObject({ phone: '+491712345678', phoneCountry: 'DE' });
  });

  it('asks for the full number when the plans cannot be had, and tries again each time', async () => {
    Object.assign(plans, { ready: false, answers: [false, false] });
    await phoneStep('0712345678');
    finish();
    await waitFor(() => expect(screen.getByTestId('simple-error')).toHaveTextContent('with +'));
    await waitFor(() => expect(screen.getByTestId('simple-finish')).toBeEnabled());
    finish();
    await waitFor(() => expect(plans.asked).toBe(2));
    expect(onFinish).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.getByTestId('simple-finish')).toBeEnabled());
    fireEvent.change(screen.getByLabelText('Phone number'), {
      target: { value: '+254 712 345678' },
    });
    finish();
    expect(sent()).toMatchObject({ phone: '+254 712 345678' });
  });

  it('asks about a suggested country when the number is no mobile there', async () => {
    await phoneStep('0712345678');
    expect(screen.getByTestId('full-phone')).toHaveTextContent('(Germany)');
    expect(screen.getByTestId('confirm-phone-country')).toHaveTextContent('from Germany?');
    finish();
    expect(onFinish).not.toHaveBeenCalled();
    expect(screen.getByRole('button', { name: 'Yes, it is' })).toHaveFocus();
    fireEvent.click(screen.getByRole('button', { name: /^No/ }));
    const country = screen.getByLabelText('Country of this number');
    expect(country).toHaveFocus();
    fireEvent.change(country, { target: { value: 'KE' } });
    expect(screen.queryByTestId('confirm-phone-country')).toBeNull();
    finish();
    expect(sent()).toMatchObject({ phone: '+254712345678', phoneCountry: 'KE' });
  });

  it('a landline is sent once they say yes', async () => {
    await phoneStep('030 901820');
    fireEvent.click(screen.getByRole('button', { name: 'Yes, it is' }));
    expect(sent()).toMatchObject({ phone: '+4930901820', phoneCountry: 'DE' });
  });

  it('does not ask about a mobile of the suggested country', async () => {
    await phoneStep('0171 2345678');
    expect(screen.queryByTestId('confirm-phone-country')).toBeNull();
    finish();
    expect(sent()).toMatchObject({ phone: '+491712345678', languages: [] });
  });
});
