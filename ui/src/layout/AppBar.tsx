import { styled } from '@mui/material/styles';
import { AppBar, UserMenu, MenuItemLink, Logout, Link } from 'react-admin';
import { Box, Typography } from '@mui/material';
import AccountIcon from '@mui/icons-material/ManageAccounts';
import BookIcon from '@mui/icons-material/Book';
import GitHubIcon from '@mui/icons-material/GitHub';
import Clock from './Clock';

import logo from '../images/dkron-logo.png';

const PREFIX = 'CustomAppBar';

const classes = {
    title: `${PREFIX}-title`,
    spacer: `${PREFIX}-spacer`,
    logo: `${PREFIX}-logo`
};

// The root is a wrapper around the bar when the layout uses appBarAlwaysOn
const StyledAppBar = styled(AppBar)({
    '& .RaAppBar-appBar': {
        borderBottom: '1px solid rgba(255, 255, 255, 0.1)',
    },
    '& .RaAppBar-toolbar': {
        minHeight: 64,
    },
    [`& .${classes.title}`]: {
        flex: 1,
        textOverflow: 'ellipsis',
        whiteSpace: 'nowrap',
        overflow: 'hidden',
    },
    [`& .${classes.spacer}`]: {
        flex: 1,
    },
    [`& .${classes.logo}`]: {
        maxWidth: "110px",
        filter: 'brightness(0) invert(1)',
    },
});

const CustomUserMenu = (props: any) => (
    <UserMenu {...props}>
        {window.DKRON_ACL_ENABLED && (
            <MenuItemLink to="/account" primaryText="My account" leftIcon={<AccountIcon />} />
        )}
        <MenuItemLink
            to="https://dkron.io/docs/basics/getting-started"
            primaryText='Documentation'
            leftIcon={<BookIcon />}
        />
        <MenuItemLink
            to="https://github.com/distribworks/dkron"
            primaryText='GitHub'
            leftIcon={<GitHubIcon />}
        />
        <Logout />
    </UserMenu>
);

const CustomAppBar = (props: any) => {

    return (
        <StyledAppBar
            {...props}
            color="primary"
            elevation={0}
            userMenu={<CustomUserMenu />}
        >
            <Box sx={{ display: 'flex', alignItems: 'center', gap: 1 }}>
                <Link to="/" style={{ display: 'flex', alignItems: 'center' }}>
                    <img src={logo} alt="Dkron" className={classes.logo} />
                </Link>
            </Box>
            <Typography
                variant="h6"
                color="inherit"
                className={classes.title}
                id="react-admin-title"
                sx={{ ml: 2 }}
            />
            <span className={classes.spacer} />
            <Box
                sx={{
                    display: { xs: 'none', sm: 'flex' },
                    alignItems: 'center',
                    gap: 2,
                    mr: 1,
                }}
            >
                <Clock />
            </Box>
        </StyledAppBar>
    );
};

export default CustomAppBar;
