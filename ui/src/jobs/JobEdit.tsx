import { ReactNode } from 'react';
import {
    AutocompleteInput,
    BooleanInput,
    Button as RaButton,
    Create,
    DateTimeInput,
    DeleteButton,
    Edit,
    ListButton,
    NumberInput,
    ReferenceInput,
    SaveButton,
    SelectInput,
    ShowButton,
    SimpleForm,
    TextInput,
    Toolbar,
    useInput,
    useRecordContext,
    ValidationError,
} from 'react-admin';
import { useFormContext, useFormState, useWatch } from 'react-hook-form';
import { useNavigate } from 'react-router-dom';
import AddTaskIcon from '@mui/icons-material/AddTask';
import ArrowBackIcon from '@mui/icons-material/ArrowBack';
import CodeIcon from '@mui/icons-material/Code';
import InfoOutlinedIcon from '@mui/icons-material/InfoOutlined';
import LockIcon from '@mui/icons-material/LockOutlined';
import NotificationsOutlinedIcon from '@mui/icons-material/NotificationsOutlined';
import PlayCircleOutlineIcon from '@mui/icons-material/PlayCircleOutline';
import RouteIcon from '@mui/icons-material/Route';
import ScheduleIcon from '@mui/icons-material/Schedule';
import SettingsIcon from '@mui/icons-material/Settings';
import TuneIcon from '@mui/icons-material/Tune';
import {
    Alert,
    Autocomplete,
    Box,
    Card,
    CardContent,
    Chip,
    Divider,
    Stack,
    TextField,
    Typography,
} from '@mui/material';
import { ProcessorsInput } from './ProcessorsInput';
import { EDITOR_ERRORS_FIELD, StringMap, StringMapInput } from './StringMapInput';
import { pagePadding } from '../layout/Page';
import { AccessInput } from './AccessInput';
import { NotificationInput } from './NotificationInput';
import { FolderInput } from './folders';
import { executorFiles } from '../files';
import { canUseJob, executorChoices, useAccess } from '../access';

const executorConfig: Record<string, { keys: string[]; defaults: StringMap }> = {
    shell: {
        keys: ['command', 'shell', 'env', 'env_file', 'cwd', 'timeout', 'mem_limit', 'payload'],
        defaults: { command: '', shell: 'true', timeout: '30s' },
    },
    http: {
        keys: [
            'method', 'url', 'headers', 'body', 'timeout', 'expectCode', 'expectBody', 'debug',
            'tlsNoVerifyPeer', 'tlsRootCAsFile', 'tlsCertificateFile', 'tlsCertificateKeyFile',
        ],
        defaults: { method: 'GET', url: '', timeout: '30', expectCode: '200' },
    },
    docker: {
        keys: ['image', 'command', 'env', 'env_file', 'volumes', 'timeout'],
        defaults: { image: '', command: '', timeout: '10m' },
    },
    kubernetes: {
        keys: ['image', 'command', 'env', 'env_file', 'context', 'namespace', 'cpu', 'memory', 'timeout'],
        defaults: { image: '', command: '', timeout: '10m' },
    },
    python: {
        keys: ['script', 'requirements', 'env', 'env_file', 'timeout', 'cache', 'index_url'],
        defaults: { script: '', requirements: '', timeout: '10m' },
    },
    grpc: {
        keys: ['url', 'body', 'headers', 'timeout', 'expectCode'],
        defaults: { url: '', timeout: '30', expectCode: '0' },
    },
    kafka: {
        keys: [
            'brokerAddress', 'topic', 'key', 'message', 'debug', 'tlsEnable',
            'tlsInsecureSkipVerify', 'saslUsername', 'saslPassword', 'saslMechanism',
        ],
        defaults: { brokerAddress: '', topic: '', message: '' },
    },
    nats: {
        keys: ['url', 'subject', 'message', 'userName', 'password', 'debug'],
        defaults: { url: '', subject: '', message: '' },
    },
    rabbitmq: {
        keys: [
            'url', 'exchange', 'queue.name', 'queue.create', 'queue.durable',
            'queue.auto_delete', 'queue.exclusive', 'message.content_type',
            'message.delivery_mode', 'message.messageId', 'message.body', 'message.base64Body',
        ],
        defaults: {
            url: 'amqp://guest:guest@localhost:5672/',
            exchange: 'amq.default',
            'queue.name': '',
            'queue.create': 'false',
        },
    },
    gcppubsub: {
        keys: ['project', 'topic', 'data', 'attributes'],
        defaults: { project: '', topic: '' },
    },
};

const getTimezones = () => {
    const intl = Intl as typeof Intl & { supportedValuesOf?: (key: 'timeZone') => string[] };
    const zones = intl.supportedValuesOf?.('timeZone') ?? [];
    return Array.from(new Set(['UTC', ...zones]));
};

const timezoneChoices = getTimezones();

const SectionCard = ({
    icon: Icon,
    title,
    description,
    children,
}: {
    icon: typeof SettingsIcon;
    title: string;
    description: string;
    children: ReactNode;
}) => (
    <Card sx={{ mb: 3, width: '100%', boxSizing: 'border-box' }}>
        <CardContent>
            <Stack direction="row" spacing={1.5} alignItems="center">
                <Box
                    sx={{
                        width: 38,
                        height: 38,
                        borderRadius: 1.5,
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'center',
                        color: 'primary.main',
                        backgroundColor: 'rgba(49, 130, 206, 0.1)',
                    }}
                >
                    <Icon fontSize="small" />
                </Box>
                <Box>
                    <Typography variant="h6" sx={{ fontWeight: 600 }}>
                        {title}
                    </Typography>
                    <Typography variant="body2" color="text.secondary">
                        {description}
                    </Typography>
                </Box>
            </Stack>
            <Divider sx={{ my: 2.5 }} />
            {children}
        </CardContent>
    </Card>
);

const FieldGrid = ({ children }: { children: ReactNode }) => (
    <Box
        sx={{
            display: 'grid',
            gridTemplateColumns: { xs: '1fr', md: 'repeat(2, minmax(0, 1fr))' },
            columnGap: 2.5,
            rowGap: 0.5,
            '& .MuiFormControl-root': { width: '100%' },
        }}
    >
        {children}
    </Box>
);

const JobFormHeader = ({ creating }: { creating: boolean }) => {
    const record = useRecordContext();
    const name = useWatch({ name: 'name' });
    const displayName = useWatch({ name: 'displayname' });
    const schedule = useWatch({ name: 'schedule' });
    const executor = useWatch({ name: 'executor' });

    return (
        <Box sx={{ mb: 3, width: '100%' }}>
            <Stack direction={{ xs: 'column', sm: 'row' }} spacing={2} alignItems={{ sm: 'center' }}>
                <Box
                    sx={{
                        width: 52,
                        height: 52,
                        flex: '0 0 auto',
                        borderRadius: 2,
                        background: 'linear-gradient(135deg, #1a365d 0%, #2c5282 100%)',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'center',
                        color: 'white',
                    }}
                >
                    {creating ? <AddTaskIcon /> : <TuneIcon />}
                </Box>
                <Box sx={{ minWidth: 0, flex: 1 }}>
                    <Typography variant="h5" sx={{ fontWeight: 650 }}>
                        {creating ? 'Create job' : `Edit ${displayName || name || record?.name || 'job'}`}
                    </Typography>
                    <Typography variant="body2" color="text.secondary">
                        {creating
                            ? 'Define when, where and how this job should run.'
                            : 'Update the schedule and execution settings without changing the job identity.'}
                    </Typography>
                </Box>
                <Stack
                    spacing={1}
                    alignItems={{ sm: 'flex-end' }}
                    sx={{ ml: { sm: 'auto' }, flex: '0 0 auto' }}
                >
                    <Stack direction="row" spacing={1} sx={{ flexWrap: 'wrap' }}>
                        {executor && <Chip size="small" icon={<CodeIcon />} label={executor} />}
                        {schedule && <Chip size="small" icon={<ScheduleIcon />} label={schedule} />}
                    </Stack>
                    <Stack direction="row" spacing={0.5}>
                        <ListButton />
                        {!creating && <ShowButton />}
                    </Stack>
                </Stack>
            </Stack>
        </Box>
    );
};

const ExecutorInput = () => {
    const access = useAccess();
    const forbidden = access && access.me.role !== 'admin' ? access.admin_executors : [];
    const { field, fieldState: { error } } = useInput({ source: 'executor' });
    return (
        <Autocomplete
            freeSolo
            options={executorChoices.filter(name => !forbidden.includes(name))}
            value={field.value || null}
            inputValue={field.value || ''}
            onChange={(_, value) => field.onChange(value ?? '')}
            onInputChange={(_, value, reason) => {
                if (reason === 'input' || reason === 'clear') field.onChange(value);
            }}
            renderInput={params => (
                <TextField
                    {...params}
                    required
                    label="Executor"
                    error={Boolean(error)}
                    helperText={error?.message ? <ValidationError error={error.message} /> : (forbidden.length
                        ? `Only admins can use: ${forbidden.join(', ')}.`
                        : 'Select a built-in executor or enter a custom plugin name.')}
                />
            )}
        />
    );
};

const TimezoneInput = () => {
    const { field, fieldState: { error } } = useInput({ source: 'timezone', defaultValue: '' });
    return (
        <Autocomplete
            options={timezoneChoices}
            value={field.value || null}
            onChange={(_, value) => field.onChange(value ?? '')}
            renderInput={params => (
                <TextField
                    {...params}
                    label="Timezone"
                    error={Boolean(error)}
                    helperText={error?.message ? <ValidationError error={error.message} /> : 'Leave empty to use the Dkron server timezone.'}
                />
            )}
        />
    );
};

const ScheduleInput = () => {
    const { setValue } = useFormContext();
    const parentJob = useWatch({ name: 'parent_job' });
    const presets = ['@manually', '@minutely', '@every 5m', '0 0 * * * *'];
    return (
        <Box sx={{ gridColumn: '1 / -1' }}>
            <TextInput
                source="schedule"
                label="Schedule"
                fullWidth
                helperText={parentJob
                    ? 'Optional when a parent job is selected. Add a schedule to allow both trigger paths.'
                    : 'Cron expression like 0 2 * * *, or a Dkron descriptor. Add a sixth field at the start for seconds.'}
            />
            <Stack direction="row" spacing={1} sx={{ mt: 0.5, mb: 2, flexWrap: 'wrap', gap: 0.5 }}>
                <Typography variant="caption" color="text.secondary" sx={{ alignSelf: 'center', mr: 0.5 }}>
                    Presets:
                </Typography>
                {presets.map(preset => (
                    <Chip
                        key={preset}
                        size="small"
                        variant="outlined"
                        label={preset}
                        onClick={() => setValue('schedule', preset, { shouldDirty: true, shouldValidate: true })}
                    />
                ))}
            </Stack>
        </Box>
    );
};

const ExecutorConfigInput = () => {
    const executor = useWatch({ name: 'executor' }) || '';
    const name = useWatch({ name: 'name' });
    const config = executorConfig[executor];
    return (
        <StringMapInput
            source="executor_config"
            label="Executor configuration"
            helperText="Configuration values are strings. For passwords and tokens use a credential, others can see the values written here."
            keyOptions={config?.keys}
            suggestedValues={config?.defaults}
            emptyText={executor
                ? `No configuration has been added for ${executor}.`
                : 'Select an executor before adding configuration.'}
            advancedLabel="Edit executor config as JSON"
            credentials
            files={executorFiles(executor, name)}
        />
    );
};

const fieldLabels: Record<string, string> = {
    name: 'Job name',
    folder: 'Folder',
    notify_on: 'When to notify',
    notify_by: 'Notify with',
    owner_email: 'Email recipients',
    telegram_chat_id: 'Telegram chats',
    team: 'Team',
    access: 'Also share with',
    schedule: 'Schedule',
    timezone: 'Timezone',
    parent_job: 'Parent job',
    starts_at: 'Starts at',
    expires_at: 'Expires at',
    executor: 'Executor',
    concurrency: 'Concurrency',
    retries: 'Retries',
    keep_executions: 'Executions to keep',
    keep_days: 'Days to keep them',
    executor_config: 'Executor configuration',
    tags: 'Target tags',
    metadata: 'Metadata',
    processors: 'Output processors',
};

// The form is long, so the errors are also listed next to the save button.
const FormErrors = () => {
    const { errors } = useFormState();
    const entries = Object.entries(errors).filter(([field]) => field !== 'root' && field !== EDITOR_ERRORS_FIELD);
    if (!entries.length) return null;
    return (
        <Alert severity="error" sx={{ width: '100%', boxSizing: 'border-box', mt: 1 }}>
            {entries.map(([field, error]) => (
                <div key={field}>
                    <strong>{fieldLabels[field] || field}:</strong>{' '}
                    {error?.message ? <ValidationError error={error.message as any} /> : 'check the marked fields.'}
                </div>
            ))}
        </Alert>
    );
};

const JobFormToolbar = ({ creating }: { creating: boolean }) => {
    const navigate = useNavigate();
    const { isDirty } = useFormState();
    const editorErrors = useWatch({ name: EDITOR_ERRORS_FIELD }) as Record<string, string | undefined> | undefined;
    const hasEditorErrors = Object.values(editorErrors ?? {}).some(Boolean);
    return (
        <Toolbar
            sx={{
                position: 'sticky',
                bottom: 0,
                zIndex: 5,
                borderTop: '1px solid',
                borderColor: 'divider',
                gap: 1,
                pb: { sm: 1 },
                flexWrap: 'wrap',
            }}
        >
            <FormErrors />
            <SaveButton
                label={creating ? 'Create job' : 'Save changes'}
                disabled={hasEditorErrors}
            />
            <RaButton label="Cancel" onClick={() => navigate(-1)}>
                <ArrowBackIcon />
            </RaButton>
            {isDirty && (
                <Chip
                    size="small"
                    color="warning"
                    variant="outlined"
                    label="Unsaved changes"
                    sx={{ ml: 'auto' }}
                />
            )}
            {!creating && <DeleteButton mutationMode="pessimistic" sx={{ ml: 'auto' }} />}
        </Toolbar>
    );
};

const isValidSlug = (value: string) => Array.from(value).every(character => {
    if (/[0-9_-]/.test(character)) return true;
    return character.toLowerCase() === character && character.toUpperCase() !== character;
});

const validateJob = (values: Record<string, any>) => {
    const errors: Record<string, string> = {};
    if (!values.name) errors.name = 'Job name is required.';
    else if (!isValidSlug(values.name)) errors.name = 'Use lowercase letters, numbers, underscores or dashes.';
    if (!values.executor) errors.executor = 'Executor is required.';
    if (!values.schedule && !values.parent_job) errors.schedule = 'A schedule or parent job is required.';
    if (values.parent_job && values.parent_job === values.name) errors.parent_job = 'A job cannot depend on itself.';
    const invalid = (list: string, valid: RegExp) =>
        (list || '').split(',').map(item => item.trim()).find(item => item && !valid.test(item));
    const badEmail = invalid(values.owner_email, /^[^\s@]+@[^\s@]+\.[^\s@]+$/);
    if (badEmail) errors.owner_email = `"${badEmail}" is not a valid email address. Separate them with commas.`;
    const badChat = invalid(values.telegram_chat_id, /^(-?[0-9]+|@[A-Za-z0-9_]+)$/);
    if (badChat) errors.telegram_chat_id = `"${badChat}" is not valid. Use a chat ID like -1001234, or @channel.`;
    if (values.retries !== undefined && (!Number.isInteger(Number(values.retries)) || Number(values.retries) < 0)) {
        errors.retries = 'Retries must be a non-negative whole number.';
    }
    Object.entries({ keep_executions: 1000, keep_days: 3650 }).forEach(([field, max]) => {
        const value = values[field];
        if (value && (!Number.isInteger(Number(value)) || Number(value) < 1 || Number(value) > max)) {
            errors[field] = `Use a whole number from 1 to ${max}, or leave it empty.`;
        }
    });
    if (values.starts_at && values.expires_at && new Date(values.starts_at) >= new Date(values.expires_at)) {
        errors.expires_at = 'Expiration must be after the start time.';
    }

    const config = (values.executor_config ?? {}) as StringMap;
    const requiredConfigKeys: Record<string, string[]> = {
        shell: ['command'],
        http: ['method', 'url'],
        docker: ['image'],
        kubernetes: ['image'],
        python: ['script'],
        grpc: ['url'],
        kafka: ['brokerAddress', 'topic'],
        nats: ['url', 'subject'],
        rabbitmq: ['url', 'queue.name'],
        gcppubsub: ['project', 'topic'],
    };
    const missingKeys = (requiredConfigKeys[values.executor] ?? []).filter(key => !config[key]);
    if (missingKeys.length) errors.executor_config = `Required configuration: ${missingKeys.join(', ')}.`;
    if (values.executor === 'gcppubsub' && !config.data && !config.attributes) {
        errors.executor_config = 'Google Pub/Sub requires data or attributes.';
    }
    const editorErrors = values[EDITOR_ERRORS_FIELD] as Record<string, string | undefined> | undefined;
    Object.entries(editorErrors ?? {}).forEach(([source, message]) => {
        if (message) errors[source] = message;
    });
    return errors;
};

const prepareJobForSave = (values: Record<string, any>) => {
    const job = { ...values };
    delete job[EDITOR_ERRORS_FIELD];
    delete job.allowed_actions;
    return job;
};

const defaultValues = {
    concurrency: 'allow',
    disabled: false,
    ephemeral: false,
    executor: 'shell',
    executor_config: {},
    metadata: {},
    processors: {},
    retries: 0,
    tags: {},
    timezone: '',
};

const JobForm = ({ creating }: { creating: boolean }) => {
    const access = useAccess();
    const record = useRecordContext();
    if (!canUseJob(record, 'edit')) {
        return (
            <Alert severity="info">
                You can't edit this job. It needs manage access, and some executors
                are only for admins.
            </Alert>
        );
    }
    if (window.DKRON_ACL_ENABLED && !access) return null;
    const canUseShell = !access || access.me.role === 'admin' || !access.admin_executors.includes('shell');
    return (
    <SimpleForm
        defaultValues={creating ? { ...defaultValues, executor: canUseShell ? 'shell' : 'http' } : undefined}
        validate={validateJob}
        warnWhenUnsavedChanges
        disableInvalidFormNotification // the toolbar lists the errors
        toolbar={<JobFormToolbar creating={creating} />}
        sx={{
            width: '100%',
            maxWidth: 1120,
            mx: 'auto',
            '& > .MuiCardContent-root': { p: 0 },
        }}
    >
        <JobFormHeader creating={creating} />

        <SectionCard
            icon={InfoOutlinedIcon}
            title="Identity and ownership"
            description="How operators identify this job."
        >
            <FieldGrid>
                {!creating && (
                    <TextInput
                        source="id"
                        label="Job ID"
                        readOnly
                        helperText="The ID is derived from the immutable job name."
                    />
                )}
                <TextInput
                    source="name"
                    label="Job name"
                    readOnly={!creating}
                    helperText={creating
                        ? 'Unique identifier using lowercase letters, numbers, underscores or dashes.'
                        : 'Job names cannot be changed safely after creation.'}
                />
                <TextInput
                    source="displayname"
                    label="Display name"
                    helperText="Optional human-friendly name shown throughout the UI."
                />
                <FolderInput />
                <TextInput
                    source="owner"
                    label="Owner"
                    readOnly
                    helperText="Set from the authenticated API identity."
                />
            </FieldGrid>
        </SectionCard>

        {access && (
            <SectionCard
                icon={LockIcon}
                title="Access"
                description="Who can see this job and what they can do with it. Admins can always do everything."
            >
                <AccessInput access={access} />
            </SectionCard>
        )}

        <SectionCard
            icon={ScheduleIcon}
            title="Schedule and dependencies"
            description="Choose the trigger, timezone and active time window."
        >
            <FieldGrid>
                <ScheduleInput />
                <TimezoneInput />
                <ReferenceInput
                    source="parent_job"
                    reference="jobs"
                    sort={{ field: 'folder', order: 'ASC' }}
                    perPage={100}
                >
                    <AutocompleteInput
                        label="Parent job"
                        optionText="name"
                        groupBy={job => job.folder || 'No folder'}
                        helperText="Run after this job completes successfully."
                    />
                </ReferenceInput>
                <DateTimeInput
                    source="starts_at"
                    label="Starts at"
                    helperText="Do not execute before this date and time."
                />
                <DateTimeInput
                    source="expires_at"
                    label="Expires at"
                    helperText="Do not execute after this date and time."
                />
            </FieldGrid>
        </SectionCard>

        <SectionCard
            icon={PlayCircleOutlineIcon}
            title="Execution"
            description="Configure the plugin, failure handling and concurrency behavior."
        >
            <FieldGrid>
                <ExecutorInput />
                <SelectInput
                    source="concurrency"
                    choices={[
                        { id: 'allow', name: 'Allow overlapping executions' },
                        { id: 'forbid', name: 'Forbid overlapping executions' },
                    ]}
                    helperText="Choose whether a new run may start while the previous run is active."
                />
                <NumberInput
                    source="retries"
                    min={0}
                    step={1}
                    helperText="Number of additional attempts after a failed execution."
                />
                {/* Keeps the next two in the same line */}
                <Box sx={{ display: { xs: 'none', md: 'block' } }} />
                <NumberInput
                    source="keep_executions"
                    label="Executions to keep"
                    min={1}
                    step={1}
                    helperText="Leave empty to use the limit of the cluster, in Job history."
                />
                <NumberInput
                    source="keep_days"
                    label="Days to keep them"
                    min={1}
                    step={1}
                    helperText="Leave empty to use the limit of the cluster. The last run is always kept."
                />
            </FieldGrid>
            <Box sx={{ mt: 2 }}>
                <ExecutorConfigInput />
            </Box>
            <Stack direction={{ xs: 'column', sm: 'row' }} spacing={{ xs: 0, sm: 4 }} sx={{ mt: 2 }}>
                <BooleanInput
                    source="disabled"
                    label="Disabled"
                    helperText="Keep the job configured without scheduling new runs."
                />
                <BooleanInput
                    source="ephemeral"
                    label="Delete after success"
                    helperText="Remove this job after its first successful execution."
                />
            </Stack>
        </SectionCard>

        <SectionCard
            icon={NotificationsOutlinedIcon}
            title="Notifications"
            description="Who is notified when this job finishes, and how."
        >
            <NotificationInput />
        </SectionCard>

        <SectionCard
            icon={RouteIcon}
            title="Targeting and output"
            description="Select target agents, attach metadata and process execution output."
        >
            <Stack spacing={3}>
                <StringMapInput
                    source="tags"
                    label="Target tags"
                    helperText="Only agents matching these tag values are eligible to run the job."
                    emptyText="No tag filter. Any eligible agent can run this job."
                />
                <Divider />
                <StringMapInput
                    source="metadata"
                    label="Metadata"
                    helperText="Searchable labels for API clients and operators."
                    emptyText="No metadata attached."
                />
                <Divider />
                <ProcessorsInput />
            </Stack>
        </SectionCard>

        <Stack direction="row" spacing={1} alignItems="center" sx={{ color: 'text.secondary', mb: 2 }}>
            <InfoOutlinedIcon fontSize="small" />
            <Typography variant="caption">
                Saving updates the job definition immediately on the Dkron leader.
            </Typography>
        </Stack>
    </SimpleForm>
    );
};

export const JobEdit = () => (
    <Edit
        actions={false}
        mutationMode="pessimistic"
        transform={prepareJobForSave}
        sx={{
            '& .RaEdit-main': { p: pagePadding },
            '& .RaEdit-card': { width: '100%', maxWidth: 1184, mx: 'auto', overflow: 'clip' /* hidden would stop the sticky toolbar */ },
        }}
    >
        <JobForm creating={false} />
    </Edit>
);

export const JobCreate = () => (
    <Create
        actions={false}
        mutationMode="pessimistic"
        transform={prepareJobForSave}
        sx={{
            '& .RaCreate-main': { p: pagePadding },
            '& .RaCreate-card': { width: '100%', maxWidth: 1184, mx: 'auto', overflow: 'clip' /* hidden would stop the sticky toolbar */ },
        }}
    >
        <JobForm creating />
    </Create>
);
