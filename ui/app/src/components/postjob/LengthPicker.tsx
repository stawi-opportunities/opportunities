import type { PostingConfig } from '@/api/posts';
import { postCopy as c } from '@/postjob/copy';
import {
  cartPrice,
  costLabel,
  costNote,
  costOf,
  lengthLabel,
  lengthOptions,
  priceFor,
  priceText,
  totalNote,
} from '@/postjob/form';
import { Choices } from './PostForm';

/** What the picker sets: how long each job stays up, and how many jobs to pay for. */
export interface LengthPick {
  days: number;
  posts: number;
}

/**
 * How long to show the job: at most two choices (a number of days, or by the
 * month), then steppers for the months and, when `jobs`, for how many jobs
 * to pay for at once, with the total paid once under them.
 */
export function LengthPicker({
  config,
  newPost,
  jobs,
  value,
  onChange,
  label,
  name,
}: {
  config: PostingConfig;
  /** A new post, or one still waiting for its first payment (the free post counts). */
  newPost: boolean;
  /** Offer paying for several jobs at once. */
  jobs: boolean;
  value: LengthPick;
  onChange: (v: LengthPick) => void;
  label: string;
  name: string;
}) {
  const options = lengthOptions(config, { newPost });
  const chosen = options.find((o) => o.days.includes(value.days)) ?? options[0];
  if (!chosen) return null;
  const days = chosen.days.includes(value.days) ? value.days : chosen.days[0]!;
  const cost = costOf(config, days, { newPost });
  const one = priceFor(config, days);
  const max = jobs && cost.kind === 'price' ? Math.max(1, config.maxPostsPerPurchase) : 1;
  const posts = Math.min(value.posts, max);
  const total = cost.kind === 'price' && one ? cartPrice(one, posts, config.rate) : null;
  const note = total ? totalNote(config, total) : '';
  const months = chosen.days.indexOf(days);
  // Several jobs are paid for with money only: a free or already paid
  // length is for this job alone.
  const pick = (d: number, n: number) =>
    onChange({ days: d, posts: costOf(config, d, { newPost }).kind === 'price' ? n : 1 });

  return (
    <div className="flex flex-col gap-4" data-testid="length-picker">
      <Choices
        label={label}
        value={chosen.key}
        options={options.map((o) => {
          const unit = costOf(config, o.days[0]!, { newPost });
          const tag = costLabel(unit);
          return {
            value: o.key,
            label: (
              <span className="flex flex-col items-center leading-tight">
                <span>{o.monthly ? c('run.monthly') : lengthLabel(o.days[0]!)}</span>{' '}
                <span className="text-sm font-normal" data-testid="cost-tag">
                  {o.monthly && unit.kind === 'price' ? c('cost.aMonth', { price: tag }) : tag}
                </span>
              </span>
            ),
          };
        })}
        onChange={(key) => {
          const next = options.find((o) => o.key === key);
          if (next) pick(next.days[0]!, posts);
        }}
        name={name}
        big
      />
      {chosen.days.length > 1 && (
        <Stepper
          label={c('run.howManyMonths')}
          value={months + 1}
          max={chosen.days.length}
          onChange={(n) => pick(chosen.days[n - 1]!, posts)}
          testId="months"
        />
      )}
      {max > 1 && (
        <Stepper
          label={c('run.howManyJobs')}
          value={posts}
          max={max}
          onChange={(n) => pick(days, n)}
          testId="jobs"
        />
      )}
      {total && (
        <p
          className="flex items-baseline justify-between gap-3 border-t border-muted pt-3"
          aria-live="polite"
          data-testid="post-total"
        >
          <span className="text-secondary">
            {posts > 1
              ? c('cost.cart', { posts, length: lengthLabel(days) })
              : c('cost.cartOne', { length: lengthLabel(days) })}
          </span>
          <span className="text-right">
            <span className="text-xl font-bold text-main">{priceText(total)}</span>
            {note && (
              <span className="block text-sm text-secondary" data-testid="total-note">
                {note}
              </span>
            )}
          </span>
        </p>
      )}
      <p className="text-sm text-secondary" data-testid="cost-note">
        {costNote(cost, days)}
        {posts > 1 && ` ${posts > 2 ? c('cost.rest', { n: posts - 1 }) : c('cost.restOne')}`}
      </p>
    </div>
  );
}

/**
 * A number picked with big − and + buttons. A button at its end is
 * aria-disabled, not disabled, so it keeps the keyboard focus.
 */
function Stepper({
  label,
  value,
  max,
  onChange,
  testId,
}: {
  label: string;
  value: number;
  max: number;
  onChange: (n: number) => void;
  testId: string;
}) {
  const button =
    'grid h-12 w-12 place-items-center rounded-full border-[1.5px] border-muted-strong text-2xl leading-none text-main aria-disabled:opacity-40';
  return (
    <div
      role="group"
      aria-label={label}
      className="flex items-center justify-between gap-3"
      data-testid={`stepper-${testId}`}
    >
      <span className="font-semibold text-main">{label}</span>
      <span className="flex items-center gap-2">
        <button
          type="button"
          className={button}
          aria-label={c('step.less', { label })}
          aria-disabled={value <= 1}
          onClick={() => value > 1 && onChange(value - 1)}
        >
          −
        </button>
        <output className="min-w-[2ch] text-center text-xl font-bold text-main">{value}</output>
        <button
          type="button"
          className={button}
          aria-label={c('step.more', { label })}
          aria-disabled={value >= max}
          onClick={() => value < max && onChange(value + 1)}
        >
          +
        </button>
      </span>
    </div>
  );
}
