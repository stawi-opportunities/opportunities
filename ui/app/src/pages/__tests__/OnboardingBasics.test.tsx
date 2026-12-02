import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import Onboarding from '../Onboarding';
import * as profile from '@/api/profile';
import * as candidates from '@/api/candidates';
import { onboardingRecentlyCompleted } from '@/utils/onboardingGate';

// A new signed-in seeker the server reports as not onboarded.
let stage = 'onboarding_required';
let entitled = false;
vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({
    state: 'authenticated',
    hasSession: true,
    ready: true,
    login: vi.fn(),
    logout: vi.fn(),
    runtime: {},
  }),
}));
vi.mock('@/hooks/useUserContext', () => ({
  useUserContext: () => ({
    stage,
    label: '',
    summary: '',
    homePath: '/onboarding/',
    dashboardAllowed: false,
    onboardingAllowed: true,
    entitled,
    subscriptionStatus: entitled ? 'active' : 'none',
    readiness: null,
    resolving: false,
    onboardingComplete: false,
  }),
}));
vi.mock('@/utils/checkout', () => ({ startCheckoutAndNavigate: vi.fn() }));
vi.mock('@/api/profile', async (orig) => ({
  ...(await orig<typeof import('@/api/profile')>()),
  fetchMeCV: vi.fn(),
  submitOnboarding: vi.fn(),
  uploadCV: vi.fn(),
  fetchProfileFields: vi.fn(),
}));
vi.mock('@/api/candidates', () => ({
  fetchOnboardingDraft: vi.fn(),
  saveOnboardingDraft: vi.fn(),
  refreshMyMatches: vi.fn(),
}));

const submit = profile.submitOnboarding as ReturnType<typeof vi.fn>;
const fetchCV = profile.fetchMeCV as ReturnType<typeof vi.fn>;
const uploadCV = profile.uploadCV as ReturnType<typeof vi.fn>;
const fetchSaved = profile.fetchProfileFields as ReturnType<typeof vi.fn>;
const fetchDraft = candidates.fetchOnboardingDraft as ReturnType<typeof vi.fn>;
const saveDraft = candidates.saveOnboardingDraft as ReturnType<typeof vi.fn>;
const refresh = candidates.refreshMyMatches as ReturnType<typeof vi.fn>;

let assign: ReturnType<typeof vi.fn>;
const original = window.location;

function setLocation(search = '') {
  Object.defineProperty(window, 'location', {
    configurable: true,
    value: {
      ...original,
      assign,
      pathname: '/onboarding/',
      search,
      href: `http://localhost/onboarding/${search}`,
    },
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  sessionStorage.clear();
  stage = 'onboarding_required';
  entitled = false;
  assign = vi.fn();
  setLocation();
  fetchDraft.mockResolvedValue({ step: 1, fields: {}, messages: [] });
  fetchCV.mockResolvedValue({ ok: true, present: false });
  fetchSaved.mockResolvedValue(null);
  saveDraft.mockResolvedValue(undefined);
  submit.mockResolvedValue({ id: 'c1', profile_id: 'p1' });
  refresh.mockResolvedValue({ ok: true, matches_written: 3, opps_scanned: 40 });
});

afterEach(() => {
  Object.defineProperty(window, 'location', { configurable: true, value: original });
});

const next = () => fireEvent.click(screen.getByTestId('basics-next'));

async function answerJobAndPlace() {
  await screen.findByText('What work are you looking for?');
  fireEvent.click(screen.getByRole('button', { name: /^Cook/ }));
  fireEvent.click(screen.getByRole('button', { name: /^House help/ }));
  next();
  await screen.findByText('Where do you want to work?');
  fireEvent.change(screen.getByLabelText('Country'), { target: { value: 'KE' } });
  fireEvent.change(screen.getByLabelText(/Town or area/), { target: { value: 'Kisumu' } });
  next();
  await screen.findByText('When can you start?');
}

describe('onboarding minimum (no CV needed)', () => {
  it('a seeker without a CV picks jobs, a country and finishes: saved, matched, shown', async () => {
    render(<Onboarding />);
    await answerJobAndPlace();
    fireEvent.change(screen.getByLabelText(/Phone number/), {
      target: { value: '+254 700 111222' },
    });
    fireEvent.click(screen.getByLabelText('Send me new jobs on WhatsApp'));
    fireEvent.click(screen.getByTestId('basics-finish'));

    await waitFor(() => expect(assign).toHaveBeenCalledWith('/dashboard/?welcome=1#matches'));
    expect(submit).toHaveBeenCalledTimes(1);
    expect(submit.mock.calls[0]![0]).toMatchObject({
      target_job_title: 'Cook',
      job_types: ['Cook', 'House help'],
      country: 'KE',
      town: 'Kisumu',
      // Kenya: English and Kiswahili by default, so Swahili postings match.
      preferred_languages: ['en', 'sw'],
      job_search_status: 'actively_looking',
      phone: '+254 700 111222',
      whatsapp_alerts: true,
      agree_terms: true,
    });
    // The first match pass runs after the save (builds the match vector).
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(submit.mock.invocationCallOrder[0]).toBeLessThan(refresh.mock.invocationCallOrder[0]!);
    expect(onboardingRecentlyCompleted()).toBe(true);
    // The phone number is never written to the autosaved draft.
    for (const call of saveDraft.mock.calls) expect(JSON.stringify(call)).not.toContain('111222');
  });

  it('asks for a job, then a country, before moving on', async () => {
    render(<Onboarding />);
    await screen.findByText('What work are you looking for?');
    next();
    expect(await screen.findByText('Pick a job or type the one you want.')).toBeVisible();
    fireEvent.change(screen.getByLabelText(/Another job/), { target: { value: 'Welder' } });
    next();
    await screen.findByText('Where do you want to work?');
    next();
    expect(await screen.findByText('Choose the country you want to work in.')).toBeVisible();
    expect(submit).not.toHaveBeenCalled();
  });

  it('a typed job wins over picks as the target title; picks stay extra titles', async () => {
    render(<Onboarding />);
    await screen.findByText('What work are you looking for?');
    fireEvent.click(screen.getByRole('button', { name: /^Driver/ }));
    fireEvent.change(screen.getByLabelText(/Another job/), { target: { value: 'Lorry driver' } });
    next();
    await screen.findByText('Where do you want to work?');
    fireEvent.change(screen.getByLabelText('Country'), { target: { value: 'NG' } });
    next();
    await screen.findByText('When can you start?');
    fireEvent.click(screen.getByTestId('basics-finish'));
    await waitFor(() => expect(submit).toHaveBeenCalled());
    expect(submit.mock.calls[0]![0]).toMatchObject({
      target_job_title: 'Lorry driver',
      job_types: ['Driver'],
      country: 'NG',
      preferred_languages: ['en'],
    });
  });

  it('limits picks to three', async () => {
    render(<Onboarding />);
    await screen.findByText('What work are you looking for?');
    for (const name of [/^Cook/, /^Driver/, /^Cleaner/, /^Nanny/]) {
      fireEvent.click(screen.getByRole('button', { name }));
    }
    expect(screen.getByRole('button', { name: /^Nanny/ })).toHaveAttribute('aria-pressed', 'false');
    expect(screen.getByText(/You can pick up to 3/)).toBeVisible();
  });

  it('rejects a phone that is not a number, but the phone stays optional', async () => {
    render(<Onboarding />);
    await answerJobAndPlace();
    fireEvent.change(screen.getByLabelText(/Phone number/), { target: { value: 'call me' } });
    fireEvent.click(screen.getByTestId('basics-finish'));
    expect(await screen.findByText(/does not look like a phone number/)).toBeVisible();
    expect(submit).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText(/Phone number/), { target: { value: '' } });
    fireEvent.click(screen.getByTestId('basics-finish'));
    await waitFor(() => expect(submit).toHaveBeenCalled());
    expect(submit.mock.calls[0]![0].phone).toBeUndefined();
  });

  it('a failed save is shown and can be retried; nothing navigates', async () => {
    submit.mockRejectedValueOnce(new Error('HTTP 503'));
    render(<Onboarding />);
    await answerJobAndPlace();
    fireEvent.click(screen.getByTestId('basics-finish'));
    expect(await screen.findByText(/couldn't save your answers \(HTTP 503\)/)).toBeVisible();
    expect(assign).not.toHaveBeenCalled();
    expect(refresh).not.toHaveBeenCalled();
    expect(onboardingRecentlyCompleted()).toBe(false);

    fireEvent.click(screen.getByTestId('basics-finish'));
    await waitFor(() => expect(assign).toHaveBeenCalledWith('/dashboard/?welcome=1#matches'));
  });

  it('a failed first match pass does not block: the answers are saved', async () => {
    refresh.mockRejectedValue(new Error('HTTP 500'));
    render(<Onboarding />);
    await answerJobAndPlace();
    fireEvent.click(screen.getByTestId('basics-finish'));
    await waitFor(() => expect(assign).toHaveBeenCalledWith('/dashboard/?welcome=1#matches'));
  });

  it('returns to the job the seeker signed in to apply for', async () => {
    setLocation('?next=%2Fjobs%2Fnurse-abc%2F%3Fapply%3D1');
    render(<Onboarding />);
    await answerJobAndPlace();
    fireEvent.click(screen.getByTestId('basics-finish'));
    await waitFor(() => expect(assign).toHaveBeenCalledWith('/jobs/nurse-abc/?apply=1'));
  });

  it('never returns to another site via ?next=', async () => {
    setLocation('?next=%2F%2Fevil.example%2F');
    render(<Onboarding />);
    await answerJobAndPlace();
    fireEvent.click(screen.getByTestId('basics-finish'));
    await waitFor(() => expect(assign).toHaveBeenCalledWith('/dashboard/?welcome=1#matches'));
  });

  it('resumes an abandoned onboarding with the earlier answers', async () => {
    fetchDraft.mockResolvedValue({
      step: 1,
      fields: { target_job_title: 'Cook', job_types: ['Cook'], country: 'UG', town: 'Gulu' },
      messages: [],
    });
    render(<Onboarding />);
    await screen.findByText('What work are you looking for?');
    expect(screen.getByRole('button', { name: /^Cook/ })).toHaveAttribute('aria-pressed', 'true');
    next();
    await screen.findByText('Where do you want to work?');
    expect(screen.getByLabelText('Country')).toHaveValue('UG');
    expect(screen.getByLabelText(/Town or area/)).toHaveValue('Gulu');
  });

  it('a CV upload pre-fills the job and the country', async () => {
    uploadCV.mockResolvedValue({
      ok: true,
      cv_length: 900,
      profile_fields: { target_job_title: 'Registered nurse', preferred_countries: ['TZ'] },
    });
    render(<Onboarding />);
    await screen.findByText('What work are you looking for?');
    const file = new File(['%PDF-1.4'], 'cv.pdf', { type: 'application/pdf' });
    fireEvent.change(document.querySelector('input[type=file]')!, { target: { files: [file] } });
    await waitFor(() =>
      expect(screen.getByLabelText(/Another job/)).toHaveValue('Registered nurse')
    );
    next();
    await screen.findByText('Where do you want to work?');
    expect(screen.getByLabelText('Country')).toHaveValue('TZ');
  });

  it('a paid seeker who was never onboarded answers, then goes straight to matches', async () => {
    entitled = true;
    setLocation('?plan=starter');
    render(<Onboarding />);
    await answerJobAndPlace();
    fireEvent.click(screen.getByTestId('basics-finish'));
    await waitFor(() => expect(assign).toHaveBeenCalledWith('/dashboard/?welcome=1#matches'));
    expect(screen.queryByRole('radiogroup', { name: 'Choose a plan' })).toBeNull();
  });

  it('came to buy (?plan=): after the answers, the plan step', async () => {
    setLocation('?plan=starter');
    render(<Onboarding />);
    await answerJobAndPlace();
    fireEvent.click(screen.getByTestId('basics-finish'));
    expect(await screen.findByRole('radiogroup', { name: 'Choose a plan' })).toBeVisible();
    expect(assign).not.toHaveBeenCalled();
  });

  it('prefills from the saved profile: a known title is a pick, the country and town are kept', async () => {
    fetchSaved.mockResolvedValue({
      target_job_title: 'Cook',
      preferred_countries: ['ug'],
      preferred_locations: ['Gulu'],
      languages: ['English', 'Kiswahili'],
    });
    render(<Onboarding />);
    await screen.findByText('What work are you looking for?');
    expect(screen.getByRole('button', { name: /^Cook/ })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByLabelText(/Another job/)).toHaveValue('');
    next();
    await screen.findByText('Where do you want to work?');
    expect(screen.getByLabelText('Country')).toHaveValue('UG');
    expect(screen.getByLabelText(/Town or area/)).toHaveValue('Gulu');
    expect(screen.getByRole('button', { name: /Kiswahili/ })).toHaveAttribute(
      'aria-pressed',
      'true'
    );
  });

  it('a saved title that is not an occupation shows as "another job"', async () => {
    fetchSaved.mockResolvedValue({
      target_job_title: 'Senior Accountant',
      preferred_roles: ['Auditor'],
    });
    render(<Onboarding />);
    await screen.findByText('What work are you looking for?');
    expect(screen.getByLabelText(/Another job/)).toHaveValue('Senior Accountant');
    next();
    expect(await screen.findByText('Where do you want to work?')).toBeVisible();
  });

  it('a remote-only profile shows "Remote (anywhere)" and keeps it on submit', async () => {
    fetchSaved.mockResolvedValue({
      target_job_title: 'Software developer',
      preferred_regions: ['remote'],
    });
    render(<Onboarding />);
    await screen.findByText('What work are you looking for?');
    next();
    await screen.findByText('Where do you want to work?');
    expect(screen.getByLabelText('Country')).toHaveValue('REMOTE');
    next();
    await screen.findByText('When can you start?');
    fireEvent.click(screen.getByTestId('basics-finish'));
    await waitFor(() => expect(submit).toHaveBeenCalled());
    expect(submit.mock.calls[0]![0]).toMatchObject({
      country: '',
      preferred_regions: ['remote'],
      target_job_title: 'Software developer',
    });
  });

  it('every East African country is offered first, and any other country can be searched', async () => {
    render(<Onboarding />);
    await screen.findByText('What work are you looking for?');
    fireEvent.click(screen.getByRole('button', { name: /^Cook/ }));
    next();
    await screen.findByText('Where do you want to work?');
    const select = screen.getByLabelText('Country') as HTMLSelectElement;
    const east = [...select.querySelectorAll('optgroup[label="East Africa"] option')].map(
      (o) => o.textContent
    );
    expect(east.slice(0, 4)).toEqual(['Kenya', 'Uganda', 'Tanzania', 'Rwanda']);
    expect(east).toEqual(expect.arrayContaining(['Burundi', 'South Sudan', 'Somalia', 'DR Congo']));
    expect(
      select.querySelectorAll('optgroup[label="Rest of Africa"] option').length
    ).toBeGreaterThan(40);

    fireEvent.change(select, { target: { value: '__other__' } });
    // Next waits for a pick from the search, so it cannot submit a stale country.
    expect(screen.getByTestId('basics-next')).toBeDisabled();
    fireEvent.change(screen.getByLabelText('Search countries'), { target: { value: 'germ' } });
    fireEvent.click(screen.getByRole('button', { name: 'Germany' }));
    expect(screen.getByRole('button', { name: 'Change country' })).toBeVisible();
    expect(screen.getByTestId('basics-next')).toBeEnabled();
    next();
    await screen.findByText('When can you start?');
    fireEvent.click(screen.getByTestId('basics-finish'));
    await waitFor(() => expect(submit).toHaveBeenCalled());
    expect(submit.mock.calls[0]![0]).toMatchObject({ country: 'DE', preferred_languages: ['en'] });
  });

  it('an employment type is not a job', async () => {
    render(<Onboarding />);
    await screen.findByText('What work are you looking for?');
    fireEvent.change(screen.getByLabelText(/Another job/), { target: { value: 'Full-time' } });
    next();
    expect(await screen.findByText(/not the hours or contract/)).toBeVisible();
  });
});
