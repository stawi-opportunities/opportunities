import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import Onboarding from '../Onboarding';
import * as profile from '@/api/profile';
import * as candidates from '@/api/candidates';
import * as checkout from '@/utils/checkout';
import { onboardingRecentlyCompleted } from '@/utils/onboardingGate';
import { resetBillingPlansCache } from '@/utils/localPrice';

// A new signed-in seeker the server reports as not onboarded.
let entitled = false;
// The visitor is in Kenya in these tests.
vi.mock('@/utils/visitorCountry', () => ({ useVisitorCountry: () => 'KE' }));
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
    stage: 'onboarding_required',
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
// The billing API prices by the caller's country: never read over the network.
vi.mock('@/api/billing', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/billing')>()),
  fetchBillingPlans: vi.fn(async () => ({
    plans: [
      {
        id: 'starter',
        price: {
          amount_minor: 130000,
          currency: 'KES',
          display: 'KES 1,300',
          methods: ['mobile_money'],
          rate_id: 'r1',
        },
        prices: [
          {
            amount_minor: 130000,
            currency: 'KES',
            display: 'KES 1,300',
            methods: ['mobile_money'],
            rate_id: 'r1',
          },
          { amount_minor: 1000, currency: 'USD', display: 'US$10', methods: ['card'] },
        ],
      },
    ],
  })),
}));

const submit = profile.submitOnboarding as ReturnType<typeof vi.fn>;
const fetchCV = profile.fetchMeCV as ReturnType<typeof vi.fn>;
const uploadCV = profile.uploadCV as ReturnType<typeof vi.fn>;
const fetchSaved = profile.fetchProfileFields as ReturnType<typeof vi.fn>;
const fetchDraft = candidates.fetchOnboardingDraft as ReturnType<typeof vi.fn>;
const saveDraft = candidates.saveOnboardingDraft as ReturnType<typeof vi.fn>;
const refresh = candidates.refreshMyMatches as ReturnType<typeof vi.fn>;
const startCheckout = checkout.startCheckoutAndNavigate as ReturnType<typeof vi.fn>;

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
  resetBillingPlansCache();
  sessionStorage.clear();
  entitled = false;
  assign = vi.fn();
  setLocation();
  fetchDraft.mockResolvedValue({ step: 1, fields: {}, messages: [] });
  fetchCV.mockResolvedValue({ ok: true, present: false });
  fetchSaved.mockResolvedValue(null);
  saveDraft.mockResolvedValue(undefined);
  submit.mockResolvedValue({ id: 'c1', profile_id: 'p1' });
  refresh.mockResolvedValue({ ok: true, matches_written: 3, opps_scanned: 40 });
  startCheckout.mockResolvedValue({});
});

afterEach(() => {
  Object.defineProperty(window, 'location', { configurable: true, value: original });
});

const tap = (name: RegExp | string) => fireEvent.click(screen.getByRole('button', { name }));
const next = () => fireEvent.click(screen.getByTestId('simple-next'));
const question = (text: string) => screen.findByRole('heading', { name: text });

/** Skip the town and the languages. */
async function skipPlace() {
  await question('Which town or area?');
  fireEvent.click(screen.getByTestId('simple-skip'));
  await question('Which languages can you work in?');
  fireEvent.click(screen.getByTestId('simple-skip'));
}

async function startSimple() {
  render(<Onboarding />);
  await question('Do you have a CV?');
  tap(/No, I don’t have a CV/);
  await question('What work do you do?');
}

describe('onboarding: "Do you have a CV?"', () => {
  it('asks first, with two large choices', async () => {
    render(<Onboarding />);
    await question('Do you have a CV?');
    const choices = within(screen.getByTestId('cv-choice')).getAllByRole('button');
    expect(choices.map((b) => b.textContent)).toEqual([
      expect.stringContaining('Yes, I have a CV'),
      expect.stringContaining('No, I don’t have a CV'),
    ]);
  });
});

describe('onboarding without a CV: one simple question per screen', () => {
  it('a house help answers only what fits the work, then sees the plan', async () => {
    await startSimple();
    tap(/^House help/);
    next();
    await question('How long have you done this work?');
    // Office fields are never asked on this path.
    expect(screen.queryByText(/salary|time zone|executive|sponsor/i)).toBeNull();
    tap(/3 to 5 years/);
    await question('Can you live at the home where you work?');
    tap(/Yes, I can live in/);
    await question('Which country do you want to work in?');
    tap(/Kenya/);
    await question('Which town or area?');
    fireEvent.change(screen.getByLabelText('Town or area'), { target: { value: 'Kisumu' } });
    next();
    await question('Which languages can you work in?');
    // The country's language is offered, not assumed.
    const sw = screen.getByRole('button', { name: 'Kiswahili' });
    expect(sw).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(sw);
    tap('English');
    next();
    await question('Can we reach you on your phone?');
    expect(screen.getByLabelText('Country of this number')).toHaveValue('KE');
    fireEvent.change(screen.getByLabelText('Phone number'), {
      target: { value: '0700 111222' },
    });
    // The number is shown in full, with its country, before it is saved.
    await waitFor(() =>
      expect(screen.getByTestId('full-phone')).toHaveTextContent('+254 700 111222 (Kenya)')
    );
    fireEvent.click(screen.getByLabelText('Send me new jobs on WhatsApp'));
    fireEvent.click(screen.getByTestId('simple-finish'));

    await screen.findByTestId('plan-comparison');
    expect(submit).toHaveBeenCalledTimes(1);
    expect(submit.mock.calls[0]![0]).toMatchObject({
      target_job_title: 'House help',
      job_types: ['House help'],
      country: 'KE',
      town: 'Kisumu',
      preferred_languages: ['sw', 'en'],
      job_search_status: 'actively_looking',
      phone: '+254700111222',
      phone_country: 'KE',
      whatsapp_alerts: true,
      work_details: { years: '3to5', live_in: 'yes' },
      experience_level: '',
      agree_terms: true,
    });
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(onboardingRecentlyCompleted()).toBe(true);
    // The phone number is never written to the autosaved draft.
    for (const call of saveDraft.mock.calls) expect(JSON.stringify(call)).not.toContain('111222');

    expect((await screen.findAllByTestId('plan-price'))[0]).toHaveTextContent('KES 1,300');
  });

  it('Subscribe opens checkout after the answers are saved', async () => {
    await startSimple();
    tap(/^Cook/);
    next();
    tap(/Less than 1 year/);
    // Any other country is found by typing its name.
    tap(/Another country/);
    fireEvent.change(screen.getByLabelText('Search countries'), { target: { value: 'ugan' } });
    tap('Uganda');
    next();
    await skipPlace();
    await question('Can we reach you on your phone?');
    fireEvent.click(screen.getByTestId('simple-finish'));
    const pay = await screen.findByTestId('subscribe-starter');
    await waitFor(() =>
      expect(pay).toHaveAccessibleName('Subscribe to Starter: KES 1,300 a month')
    );
    fireEvent.click(pay);
    await waitFor(() => expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'starter' }));
    expect(submit).toHaveBeenCalledTimes(1);
  });

  it('a rider is asked about a licence and a motorbike; a cook is not', async () => {
    await startSimple();
    tap(/^Motorbike rider/);
    next();
    tap(/More than 5 years/);
    await question('Do you have a driving licence?');
    tap(/^Yes/);
    await question('Do you have your own motorbike?');
    tap(/^No/);
    await question('Which country do you want to work in?');
    // A rider cannot work from home: no remote choice.
    expect(screen.queryByRole('button', { name: /From home/ })).toBeNull();
  });

  it('needs a job before moving on; "Other job" takes a typed one', async () => {
    await startSimple();
    next();
    expect(await screen.findByTestId('simple-error')).toHaveTextContent('Tap the work you do');
    fireEvent.click(screen.getByTestId('other-job'));
    fireEvent.change(screen.getByLabelText('Type the work you do'), {
      target: { value: 'Welder' },
    });
    next();
    await question('How long have you done this work?');
  });

  it('an employment type is not a job', async () => {
    await startSimple();
    fireEvent.click(screen.getByTestId('other-job'));
    fireEvent.change(screen.getByLabelText('Type the work you do'), {
      target: { value: 'part-time' },
    });
    next();
    expect(await screen.findByTestId('simple-error')).toHaveTextContent('not the hours');
  });

  it('limits picks to three', async () => {
    await startSimple();
    for (const j of [/^Cook/, /^Waiter/, /^Cleaner/]) tap(j);
    tap(/^Nanny/);
    expect(screen.getByTestId('simple-error')).toHaveTextContent('up to 3');
    expect(screen.getByRole('button', { name: /^Nanny/ })).toHaveAttribute('aria-pressed', 'false');
  });

  it('a phone from another country keeps its own', async () => {
    await startSimple();
    tap(/^Cook/);
    next();
    tap(/Less than 1 year/);
    tap(/Another country/);
    fireEvent.change(screen.getByLabelText('Search countries'), { target: { value: 'german' } });
    tap('Germany');
    next();
    await skipPlace();
    await question('Can we reach you on your phone?');
    fireEvent.change(screen.getByLabelText('Phone number'), { target: { value: '0772 123456' } });
    fireEvent.change(screen.getByLabelText('Country of this number'), { target: { value: '' } });
    fireEvent.change(screen.getByLabelText('Country of this number'), { target: { value: 'UG' } });
    await waitFor(() =>
      expect(screen.getByTestId('full-phone')).toHaveTextContent('+256 772 123456 (Uganda)')
    );
    fireEvent.click(screen.getByTestId('simple-finish'));
    await screen.findByTestId('plan-comparison');
    expect(submit.mock.calls[0]![0]).toMatchObject({
      country: 'DE',
      phone: '+256772123456',
      phone_country: 'UG',
      // Skipped: nothing is said, not "only English".
      preferred_languages: [],
    });
  });

  it('rejects a phone that is not a number, but the phone stays optional', async () => {
    await startSimple();
    tap(/^Cook/);
    next();
    tap(/1 to 2 years/);
    tap(/Kenya/);
    await skipPlace();
    await question('Can we reach you on your phone?');
    fireEvent.change(screen.getByLabelText('Phone number'), { target: { value: 'call me' } });
    fireEvent.click(screen.getByTestId('simple-finish'));
    expect(await screen.findByTestId('simple-error')).toHaveTextContent('phone number');
    expect(submit).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText('Phone number'), { target: { value: '' } });
    fireEvent.click(screen.getByTestId('simple-finish'));
    await waitFor(() => expect(submit).toHaveBeenCalledTimes(1));
  });

  it('Back goes one screen back, and from the first screen to the CV question', async () => {
    await startSimple();
    tap(/^Cook/);
    next();
    await question('How long have you done this work?');
    fireEvent.click(screen.getByTestId('simple-back'));
    await question('What work do you do?');
    expect(screen.getByRole('button', { name: /^Cook/ })).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(screen.getByTestId('simple-back'));
    await question('Do you have a CV?');
  });

  it('a failed save is shown and can be retried; nothing navigates', async () => {
    submit.mockRejectedValueOnce(new Error('HTTP 503'));
    await startSimple();
    tap(/^Cook/);
    next();
    tap(/1 to 2 years/);
    tap(/Kenya/);
    await skipPlace();
    fireEvent.click(await screen.findByTestId('simple-finish'));
    expect(await screen.findByRole('alert')).toHaveTextContent("We couldn't save your answers");
    expect(assign).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId('simple-finish'));
    await screen.findByTestId('plan-comparison');
  });

  it('a seeker with a plan goes straight to their matches', async () => {
    entitled = true;
    await startSimple();
    tap(/^Cook/);
    next();
    tap(/1 to 2 years/);
    tap(/Kenya/);
    await skipPlace();
    fireEvent.click(await screen.findByTestId('simple-finish'));
    await waitFor(() => expect(assign).toHaveBeenCalledWith('/dashboard/?welcome=1#matches'));
    expect(screen.queryByTestId('plan-comparison')).toBeNull();
  });

  it('resumes an abandoned onboarding with the earlier answers', async () => {
    fetchDraft.mockResolvedValue({
      step: 1,
      fields: { target_job_title: 'Cook', job_types: ['Cook'] },
      messages: [],
    });
    render(<Onboarding />);
    await question('What work do you do?');
    expect(screen.getByRole('button', { name: /^Cook/ })).toHaveAttribute('aria-pressed', 'true');
  });
});

describe('onboarding with a CV: confirm what was read, add what is missing', () => {
  const read = {
    target_job_title: 'Registered Nurse',
    preferred_roles: ['Registered Nurse', 'Midwife'],
    experience_level: 'mid',
    years_experience: 4,
    languages: ['English', 'Kiswahili'],
    strong_skills: ['Triage', 'Wound care'],
    education_history: [{ degree: 'Diploma', field: 'Nursing', school: 'KMTC Kisumu' }],
    cv_contact_ids: ['c1'],
  };

  async function upload() {
    render(<Onboarding />);
    await question('Do you have a CV?');
    tap(/Yes, I have a CV/);
    await question('Upload your CV');
    const input = document.querySelector('input[type=file]') as HTMLInputElement;
    fireEvent.change(input, {
      target: { files: [new File(['%PDF-1.4'], 'amina.pdf', { type: 'application/pdf' })] },
    });
  }

  it('pre-fills everything found and asks only for the missing country', async () => {
    uploadCV.mockResolvedValue({ ok: true, cv_length: 10, profile_fields: read });
    await upload();
    await question('Check your answers and add what is missing');
    expect(screen.getByLabelText(/The job you want/)).toHaveValue('Registered Nurse');
    expect(screen.getByLabelText(/Your experience/)).toHaveValue('mid');
    const found = screen.getByTestId('cv-found');
    expect(found).toHaveTextContent('Triage');
    expect(found).toHaveTextContent('Diploma, Nursing, KMTC Kisumu');
    expect(found).toHaveTextContent('We saved 1 contact detail from your CV.');
    expect(screen.getByText('Not in your CV')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('cv-confirm'));
    expect(await screen.findByRole('alert')).toHaveTextContent('Choose the country');
    expect(submit).not.toHaveBeenCalled();

    fireEvent.change(screen.getByLabelText(/Country you want to work in/), {
      target: { value: 'KE' },
    });
    fireEvent.click(screen.getByTestId('cv-confirm'));
    await screen.findByTestId('plan-comparison');
    expect(submit.mock.calls[0]![0]).toMatchObject({
      target_job_title: 'Registered Nurse',
      job_types: ['Midwife'],
      experience_level: 'mid',
      country: 'KE',
      preferred_languages: ['en', 'sw'],
    });
    expect(submit.mock.calls[0]![0].work_details).toBeUndefined();
  });

  it('waits for a slow reading, then shows what the profile holds', async () => {
    uploadCV.mockResolvedValue({ ok: true, cv_length: 10, structure_job_id: 'job1' });
    fetchCV.mockResolvedValueOnce({ ok: true, present: false }).mockResolvedValue({
      ok: true,
      present: true,
      structure_job_id: 'job1',
      structure_status: 'done',
      profile_fields: { ...read, preferred_countries: ['KE'] },
    });
    await upload();
    await question('Here is what we found. Is it right?');
    expect(screen.getByLabelText(/The job you want/)).toHaveValue('Registered Nurse');
  });

  it('a failed check while reading shows the review with a note, never a stuck spinner', async () => {
    uploadCV.mockResolvedValue({ ok: true, cv_length: 10, structure_job_id: 'job1' });
    fetchCV
      .mockResolvedValueOnce({ ok: true, present: false })
      .mockRejectedValue(new Error('HTTP 502'));
    fetchSaved
      .mockResolvedValueOnce(null)
      .mockResolvedValue({ target_job_title: 'Registered Nurse' });
    await upload();
    await question('Check your answers and add what is missing');
    expect(screen.getByText(/We are still reading your CV/)).toBeInTheDocument();
    expect(screen.getByLabelText(/The job you want/)).toHaveValue('Registered Nurse');
  });

  it('"I don\'t have a CV" during an upload stops it: the simple path stays', async () => {
    let finish: (v: unknown) => void = () => undefined;
    uploadCV.mockReturnValue(new Promise((r) => (finish = r)));
    await upload();
    fireEvent.click(await screen.findByTestId('cv-none'));
    await question('What work do you do?');
    finish({ ok: true, cv_length: 10, profile_fields: read });
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.getByRole('heading', { name: 'What work do you do?' })).toBeInTheDocument();
  });

  it('"I don\'t have a CV" switches to the simple questions', async () => {
    render(<Onboarding />);
    await question('Do you have a CV?');
    tap(/Yes, I have a CV/);
    fireEvent.click(await screen.findByTestId('cv-none'));
    await question('What work do you do?');
  });

  it('a seeker with a CV on file opens on the review', async () => {
    fetchCV.mockResolvedValue({ ok: true, present: true });
    fetchSaved.mockResolvedValue({ ...read, preferred_countries: ['UG'] });
    render(<Onboarding />);
    await question('Here is what we found. Is it right?');
    expect(screen.getByLabelText(/Country you want to work in/)).toHaveValue('UG');
  });
});
