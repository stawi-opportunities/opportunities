with l as (
 select canonical_id, title, issuing_entity, kind, attributes->>'seniority' seniority, country, city, remote, deadline, embedding::text emb, coalesce(attributes->'categories'->>0,'') cat,
 case
  when coalesce(attributes->'categories'->>0,'')='healthcare' then 'health'
  when title ~* '\m(nurse|nursing|midwife|clinical officer|physician|doctor|pharmacist|medical officer|dentist|paramedic|caregiver|healthcare assistant|radiograph|physiotherap|therapist|surgeon|laboratory technolog)' then 'health'
  when title ~* '\m(software|developer|devops|full[- ]?stack|backend|front[- ]?end|react|python|java|golang|sre|cloud engineer|mobile app|android|ios|qa engineer|data engineer|data scientist|machine learning)' then 'tech'
  when title ~* '\m(accountant|accounting|auditor|audit|financial analyst|finance|bookkeep|tax |treasury|payroll|credit analyst|controller)' then 'finance'
  when title ~* '\m(teacher|lecturer|tutor|professor|instructor|teaching|curriculum|headteacher)' then 'education'
  when title ~* '\m(human resources|recruiter|recruitment|talent acquisition|hr )' then 'hr'
  when title ~* '\m(sales|account executive|business development|sdr|account manager)' then 'sales'
  when title ~* '\m(driver|logistics|warehouse|supply chain|courier|dispatch|forklift|freight)' then 'logistics'
  when title ~* '\m(chefs?\M(?! (de|du|fe))|cook|waiter|waitress|hotel(?!bau)|barista|restaurant|housekeep|bartender|kitchen)' then 'hospitality'
  when title ~* '\m(civil engineer|mechanical engineer|electrical engineer|structural|site engineer|quantity surveyor|process engineer|petroleum|mining engineer|geolog)' then 'engineering'
  when title ~* '\m(lawyer|attorney|legal|paralegal|counsel|advocate|compliance officer|solicitor)' then 'legal'
  when title ~* '\m(customer support|customer service|call cent|help ?desk|support agent)' then 'support'
  when title ~* '\m(graphic design|ui/ux|ux design|product designer|illustrator|video editor|animator)' then 'design'
 end as field
 from opportunities where hidden=false and status='active' and embedding is not null and kind='job'
 and title !~* '(chef\.|chef de|ai tutor|fitness|health and safety|health & safety)' and not (title ~* 'engineer' and title ~* '(principal|tutor|delivery)' and title !~* '(software|mechanical|civil|electrical|structural)')
), r as (select *, row_number() over (partition by field order by md5(canonical_id)) rn from l where field is not null)
select json_build_object('id',canonical_id,'title',title,'company',issuing_entity,'kind',kind,'category',cat,'seniority',seniority,'country',country,'city',city,'remote',remote,'field',field,'emb',emb) from r where rn<= case when field in ('tech','sales','finance','hr','education') then 60 else 100 end;
