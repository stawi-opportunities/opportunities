import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { allCountries } from '@/constants/countries';
import { __resetVisitorCountryForTests } from '@/utils/visitorCountry';
import { CountryPicker } from '../CountryPicker';

function visitFrom(body: unknown, ok = true) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(JSON.stringify(body), { status: ok ? 200 : 404 }))
  );
}

function Picker({ onPick }: { onPick?: (c: string) => void }) {
  const [v, setV] = useState('');
  return (
    <CountryPicker
      id="cc"
      value={v}
      chooseLabel="Choose a country"
      onChange={(c) => {
        setV(c);
        onPick?.(c);
      }}
    />
  );
}

const options = () =>
  [...(screen.getByRole('combobox') as HTMLSelectElement).options].map((o) => o.textContent);

beforeEach(() => __resetVisitorCountryForTests());
afterEach(() => vi.unstubAllGlobals());

describe('CountryPicker', () => {
  it.each([
    ['BR', 'Brazil'],
    ['DE', 'Germany'],
    ['IN', 'India'],
    ['US', 'United States'],
    ['KE', 'Kenya'],
  ])("puts the visitor's country first (%s), then every country by name", async (code, name) => {
    visitFrom({ country: code });
    render(<Picker />);
    await vi.waitFor(() => expect(options()[1]).toBe(name));
    const rest = options().slice(4);
    expect(rest).toHaveLength(allCountries().length - 1);
    expect(rest).toEqual([...rest].sort((a, b) => a!.localeCompare(b!, 'en')));
    expect(rest).not.toContain(name);
  });

  it.each([
    ['unknown', { country: '' }, true],
    ['not a country', { country: 'XX' }, true],
    ['no answer', {}, false],
  ])('prefers no country when the visitor is %s', async (_n, body, ok) => {
    visitFrom(body, ok);
    render(<Picker />);
    await vi.waitFor(() => expect(fetch).toHaveBeenCalled());
    await Promise.resolve();
    expect(options().slice(0, 3)).toEqual([
      'Choose a country',
      'Remote (anywhere)',
      'Search countries…',
    ]);
    expect(options()).toHaveLength(3 + allCountries().length);
  });

  it('finds a country by typing part of its name, with or without accents', () => {
    visitFrom({ country: '' });
    const onPick = vi.fn();
    render(<Picker onPick={onPick} />);
    fireEvent.change(screen.getByRole('combobox'), { target: { value: '__search__' } });
    const box = screen.getByLabelText('Search countries');
    fireEvent.change(box, { target: { value: 'cote d' } });
    expect(screen.getByRole('button', { name: "Côte d'Ivoire" })).toBeInTheDocument();
    fireEvent.change(box, { target: { value: 'ger' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(onPick).toHaveBeenCalledWith('DE');
    expect(screen.queryByLabelText('Search countries')).toBeNull();
    expect(screen.getByRole('combobox')).toHaveValue('DE');
  });
});
