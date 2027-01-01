/**
 * PreferencesSection: the language select and time zone combobox of the account page.
 */

import { useId, useMemo, useState } from 'react'
import Autocomplete, { autocompleteClasses } from '@mui/material/Autocomplete'
import Box from '@mui/material/Box'
import ListSubheader from '@mui/material/ListSubheader'
import MenuItem from '@mui/material/MenuItem'
import Skeleton from '@mui/material/Skeleton'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { useQueryClient } from '@tanstack/react-query'
import {
  getAuthnProfileGetQueryKey,
  useAuthnProfilePatch,
} from '@speed/api-sdk'
import {
  formatTimeZoneOffset,
  languageDisplayName,
  readSupportedLanguages,
  switchLanguage,
} from '@speed/i18n'
import {
  SectionCard,
  useInertSelectMenu,
  useWriteFeedback,
} from '@speed/ui-kit'
import { AccountAsyncSection } from './internal/async-section.js'
import { useProfileQuery } from './internal/queries.js'
import {
  buildTimeZoneChoices,
  matchesTimeZoneQuery,
  type TimeZoneChoice,
} from './internal/time-zone-options.js'
import { useAccountUiTranslation } from './internal/translation.js'
import { WriteFeedbackRegion } from './internal/write-feedback.js'
import { ACCOUNT_UI_NAMESPACE } from './resources.js'

// [] when the engine cannot produce a list; the combobox then offers "not
// chosen", the common zones and the stored value, never a fabricated list.
function supportedTimeZones(): readonly string[] {
  try {
    const values = Intl.supportedValuesOf('timeZone')
    return [...values].sort()
  } catch {
    return []
  }
}

/** The zone '' stands for the "not chosen" entry. */
const NOT_CHOSEN_ZONE = ''

/** The language select and time-zone combobox over the profile's own PATCH. */
export function PreferencesSection() {
  const { t, i18n } = useAccountUiTranslation()
  const queryClient = useQueryClient()
  const { data, isPending, isFetching, error, refetch } = useProfileQuery()
  const patchProfile = useAuthnProfilePatch()
  const languageFeedback = useWriteFeedback()
  const timezoneFeedback = useWriteFeedback()
  const languageMenu = useInertSelectMenu()
  const timeZoneTitleId = useId()
  const timeZoneGroupId = useId()

  const languageOptions = useMemo(
    () => readSupportedLanguages(i18n),
    [i18n],
  )
  const timeZoneOptions = useMemo(() => supportedTimeZones(), [])
  const [mountedAt] = useState(() => new Date())

  const pending = isPending && data === undefined
  // Read-only rather than disabled: a select keeps focus while the write runs.
  const saving =
    patchProfile.isPending || languageFeedback.pending || timezoneFeedback.pending

  const storedLocale = data?.locale ?? ''
  const storedTimezone = data?.time_zone ?? ''

  const timeZoneChoices = useMemo(() => {
    const notChosen: TimeZoneChoice = {
      zone: NOT_CHOSEN_ZONE,
      city: t('preferences.timezone.notChosen'),
      offset: '',
      common: true,
    }
    return [
      notChosen,
      ...buildTimeZoneChoices({
        zones: timeZoneOptions,
        stored: storedTimezone,
        language: i18n.language,
        offsetOf: (zone) => formatTimeZoneOffset(zone, mountedAt),
        commonCity: (key) => t(`preferences.timezone.cities.${key}`),
      }),
    ]
  }, [t, i18n.language, timeZoneOptions, storedTimezone, mountedAt])

  function timeZoneText(choice: TimeZoneChoice): string {
    if (choice.zone === NOT_CHOSEN_ZONE || choice.offset === '') {
      return choice.city
    }
    return t('preferences.timezone.option', {
      city: choice.city,
      offset: choice.offset,
      interpolation: { escapeValue: false },
    })
  }

  const selectedTimeZone =
    timeZoneChoices.find((choice) => choice.zone === storedTimezone) ??
    timeZoneChoices[0]!

  const [timeZoneInput, setTimeZoneInput] = useState(() =>
    timeZoneText(selectedTimeZone),
  )

  function saveLocale(locale: string): Promise<void> {
    return languageFeedback.run(async () => {
      await patchProfile.mutateAsync({ data: { locale } })
      // The empty string is the clearing value, not a language.
      if (locale !== '') {
        await switchLanguage(i18n, locale)
      }
      await queryClient.invalidateQueries({
        queryKey: getAuthnProfileGetQueryKey(),
      })
      const target = locale === '' ? i18n.language : locale
      const translate = i18n.getFixedT(target, ACCOUNT_UI_NAMESPACE)
      if (locale === '') {
        return translate('preferences.language.followsDevice')
      }
      return translate('preferences.language.saved', {
        value: languageDisplayName(locale, target, languageOptions),
        interpolation: { escapeValue: false },
      })
    })
  }

  function saveTimezone(choice: TimeZoneChoice): Promise<void> {
    const timezone = choice.zone
    return timezoneFeedback.run(async () => {
      await patchProfile.mutateAsync({ data: { time_zone: timezone } })
      await queryClient.invalidateQueries({
        queryKey: getAuthnProfileGetQueryKey(),
      })
      if (timezone === '') {
        return t('preferences.timezone.followsDevice')
      }
      return t('preferences.timezone.saved', {
        value: timeZoneText(choice),
        interpolation: { escapeValue: false },
      })
    })
  }

  return (
    <SectionCard title={t('preferences.title')}>
      <AccountAsyncSection
        pending={pending}
        payload={data}
        empty={false}
        error={error}
        refreshing={isFetching}
        loading={
          <Box
            role="status"
            aria-label={t('preferences.loading')}
            aria-busy="true"
          >
            <Skeleton variant="text" width="42%" />
            <Skeleton variant="text" width="58%" />
          </Box>
        }
        errorState={{
          title: t('preferences.error.title'),
          description: t('preferences.error.description'),
          retryLabel: t('preferences.retry'),
          onRetry: () => void refetch(),
        }}
      >
        {() => (
          <Box sx={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
            <Box sx={{ display: 'flex', flexDirection: 'column' }}>
              <Typography variant="body1" sx={{ fontWeight: 600 }}>
                {t('preferences.language.label')}
              </Typography>
              <TextField
                select
                fullWidth
                sx={{ mt: 0.5, maxWidth: '24rem' }}
                slotProps={{
                  input: { readOnly: saving },
                  // displayEmpty: without it the empty-string "not chosen"
                  // value renders blank instead of the option's label.
                  select: {
                    ...languageMenu,
                    displayEmpty: true,
                    slotProps: {
                      input: {
                        'aria-label': t('preferences.language.label'),
                      },
                    },
                  },
                }}
                value={storedLocale}
                onChange={(event) => {
                  void saveLocale(event.target.value)
                }}
                helperText={t('preferences.language.helper')}
              >
                <MenuItem value="">
                  {t('preferences.language.notChosen')}
                </MenuItem>
                {languageOptions.map((option) => (
                  <MenuItem key={option} value={option}>
                    {languageDisplayName(option, option, languageOptions)}
                  </MenuItem>
                ))}
              </TextField>
              <WriteFeedbackRegion outcome={languageFeedback.outcome} />
            </Box>

            <Box sx={{ display: 'flex', flexDirection: 'column' }}>
              <Typography
                id={timeZoneTitleId}
                variant="body1"
                sx={{ fontWeight: 600 }}
              >
                {t('preferences.timezone.label')}
              </Typography>
              <Autocomplete<TimeZoneChoice, false, true, false>
                // The input carries no label of its own, so the listbox's
                // default reference to one would point at nothing.
                slotProps={{
                  listbox: {
                    'aria-labelledby': timeZoneTitleId,
                    sx: { maxHeight: 'min(40vh, 14.5rem)' },
                  },
                }}
                options={timeZoneChoices}
                value={selectedTimeZone}
                // A picked option is not echoed into the input: the input keeps
                // the stored zone until the write lands, so a refused write
                // leaves it on the stored value.
                inputValue={timeZoneInput}
                onInputChange={(_event, text, reason) => {
                  setTimeZoneInput(
                    reason === 'selectOption'
                      ? timeZoneText(selectedTimeZone)
                      : text,
                  )
                }}
                onChange={(_event, choice) => {
                  void saveTimezone(choice)
                }}
                groupBy={(choice) =>
                  choice.common
                    ? t('preferences.timezone.groups.common')
                    : t('preferences.timezone.groups.other')
                }
                // MUI's default group is a bare <li> holding a <ul> inside the
                // listbox, which axe reports as list and listitem violations.
                renderGroup={(params) => {
                  const labelId = `${timeZoneGroupId}-group-${params.key}`
                  return (
                    <li key={params.key} role="presentation">
                      <ListSubheader
                        id={labelId}
                        component="div"
                        className={autocompleteClasses.groupLabel}
                        // -8 cancels the listbox's fixed 8px top padding, which
                        // is not a theme spacing step, so a stuck title sits flush.
                        sx={{ bgcolor: 'background.paper', top: -8 }}
                      >
                        {params.group}
                      </ListSubheader>
                      <Box
                        component="ul"
                        role="group"
                        aria-labelledby={labelId}
                        className={autocompleteClasses.groupUl}
                        sx={{
                          p: 0,
                          [`& .${autocompleteClasses.option}`]: { pl: 3 },
                        }}
                      >
                        {params.children}
                      </Box>
                    </li>
                  )
                }}
                getOptionLabel={timeZoneText}
                isOptionEqualToValue={(option, value) =>
                  option.zone === value.zone
                }
                filterOptions={(choices, state) => {
                  const query = state.inputValue.trim()
                  if (query === '') {
                    return choices
                  }
                  return choices.filter(
                    (choice) =>
                      choice.zone !== NOT_CHOSEN_ZONE &&
                      matchesTimeZoneQuery(choice, query),
                  )
                }}
                noOptionsText={t('preferences.timezone.noMatch')}
                renderOption={(props, choice) => {
                  const { key, ...optionProps } = props
                  return (
                    <Box
                      component="li"
                      key={key}
                      {...optionProps}
                      aria-label={timeZoneText(choice)}
                      sx={{ display: 'flex', alignItems: 'center', gap: 1 }}
                    >
                      <Box component="span" sx={{ flex: 1, minWidth: 0 }}>
                        {choice.city}
                      </Box>
                      {choice.offset === '' ? null : (
                        <Box
                          component="span"
                          sx={{
                            color: 'text.secondary',
                            fontVariantNumeric: 'tabular-nums',
                          }}
                        >
                          {choice.offset}
                        </Box>
                      )}
                    </Box>
                  )
                }}
                renderInput={(params) => (
                  <TextField
                    {...params}
                    sx={{ mt: 0.5, maxWidth: '24rem' }}
                    helperText={t('preferences.timezone.helper')}
                    slotProps={{
                      ...params.slotProps,
                      htmlInput: {
                        ...params.slotProps.htmlInput,
                        'aria-label': t('preferences.timezone.label'),
                      },
                    }}
                  />
                )}
                disableClearable
                readOnly={saving}
              />
              <WriteFeedbackRegion outcome={timezoneFeedback.outcome} />
            </Box>
          </Box>
        )}
      </AccountAsyncSection>
    </SectionCard>
  )
}
